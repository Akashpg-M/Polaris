package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/application/orchestrator"
	"github.com/Akashpg-M/polaris/backend/internal/application/outbox"
	"github.com/Akashpg-M/polaris/backend/internal/application/stream"
	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/Akashpg-M/polaris/backend/internal/core/registry"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	operatorPrincipalKey = "operator_principal"
	requestIDKey         = "request_id"
)

func RequestID(c *gin.Context) string {
	if value, ok := c.Get(requestIDKey); ok {
		if id, valid := value.(string); valid && id != "" {
			return id
		}
	}
	v := c.GetHeader("X-Request-ID")
	if v == "" {
		v = auth.NewID()
	}
	c.Set(requestIDKey, v)
	return v
}
func Principal(c *gin.Context) (auth.OperatorPrincipal, bool) {
	v, ok := c.Get(operatorPrincipalKey)
	if !ok {
		return auth.OperatorPrincipal{}, false
	}
	p, ok := v.(auth.OperatorPrincipal)
	return p, ok
}

type RegistryAPI struct {
	store                               *repository.RegistryStore
	redis                               *redis.Client
	staleAfter, offlineAfter, ticketTTL time.Duration
	lifecycleHook                       func(tenant, device, status string)
	projectionRebuilder                 *stream.ProjectionRebuilder
	outboxRelay                         *outbox.Relay
}

type PredictedZoneProvider interface {
	GetTargetZones(context.Context, string) ([]orchestrator.Zone, error)
}

func PredictedZonesHandler(provider PredictedZoneProvider) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := tenantFor(c)
		if !ok {
			apiError(c, http.StatusBadRequest, "TENANT_REQUIRED", "Tenant scope is required")
			return
		}
		if provider == nil {
			apiError(c, http.StatusServiceUnavailable, "PREDICTION_UNAVAILABLE", "Predicted zones are unavailable")
			return
		}
		zones, err := provider.GetTargetZones(c.Request.Context(), tenant)
		if err != nil {
			apiError(c, http.StatusServiceUnavailable, "PREDICTION_UNAVAILABLE", "Predicted zones are unavailable")
			return
		}
		apiData(c, http.StatusOK, zones)
	}
}

func (a *RegistryAPI) SetLifecycleHook(fn func(tenant, device, status string)) { a.lifecycleHook = fn }
func (a *RegistryAPI) SetProjectionRebuilder(rebuilder *stream.ProjectionRebuilder) {
	a.projectionRebuilder = rebuilder
}
func (a *RegistryAPI) SetOutboxRelay(relay *outbox.Relay) { a.outboxRelay = relay }

func NewRegistryAPI(store *repository.RegistryStore, redisClient *redis.Client, staleAfter, offlineAfter, ticketTTL time.Duration) *RegistryAPI {
	return &RegistryAPI{store: store, redis: redisClient, staleAfter: staleAfter, offlineAfter: offlineAfter, ticketTTL: ticketTTL}
}

func (a *RegistryAPI) Middleware(permission string) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			apiError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "Operator API key is required")
			c.Abort()
			return
		}
		p, err := a.store.ResolveOperator(c.Request.Context(), strings.TrimSpace(strings.TrimPrefix(header, "Bearer ")))
		if err != nil {
			apiError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "Operator API key is invalid")
			c.Abort()
			return
		}
		if !auth.Can(p.Role, permission) {
			apiError(c, http.StatusForbidden, "FORBIDDEN", "Role does not permit this operation")
			c.Abort()
			return
		}
		c.Set(operatorPrincipalKey, p)
		c.Next()
	}
}
func apiData(c *gin.Context, status int, data interface{}) {
	c.JSON(status, gin.H{"data": data, "request_id": RequestID(c)})
}
func apiError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "request_id": RequestID(c)})
}
func registryError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		apiError(c, 404, "NOT_FOUND", "Resource was not found")
	case errors.Is(err, repository.ErrConflict):
		apiError(c, 409, "CONFLICT", "Resource already exists")
	case errors.Is(err, repository.ErrInvalidTransition):
		apiError(c, 409, "INVALID_LIFECYCLE_TRANSITION", "Lifecycle transition is not allowed")
	case errors.Is(err, repository.ErrForbidden):
		apiError(c, 403, "FORBIDDEN", "Operation is not permitted")
	default:
		apiError(c, 500, "INTERNAL_ERROR", "Registry operation failed")
	}
}
func tenantFor(c *gin.Context) (string, bool) {
	p, ok := Principal(c)
	if !ok {
		return "", false
	}
	if p.Role == auth.PlatformAdmin {
		tenant := c.GetHeader("X-Tenant-ID")
		if tenant == "" {
			tenant = c.Query("tenant_id")
		}
		return tenant, tenant != ""
	}
	return p.TenantID, p.TenantID != ""
}

func (a *RegistryAPI) Register(r *gin.RouterGroup) {
	r.GET("/me", a.Middleware("read"), a.me)
	r.POST("/operator-keys", a.Middleware("mutate"), a.issueOperatorKey)
	r.GET("/operator-keys", a.Middleware("mutate"), a.listOperatorKeys)
	r.POST("/operator-keys/:api_key_id/revoke", a.Middleware("mutate"), a.revokeOperatorKey)
	r.POST("/operator-keys/:api_key_id/rotate", a.Middleware("mutate"), a.rotateOperatorKey)
	r.POST("/tenants", a.Middleware("mutate"), a.createTenant)
	r.GET("/tenants/:tenant_id", a.Middleware("read"), a.getTenant)
	r.PATCH("/tenants/:tenant_id", a.Middleware("mutate"), a.patchTenant)
	r.POST("/projects", a.Middleware("mutate"), a.createProject)
	r.GET("/projects", a.Middleware("read"), a.listProjects)
	r.GET("/projects/:project_id", a.Middleware("read"), a.getProject)
	r.PATCH("/projects/:project_id", a.Middleware("mutate"), a.patchProject)
	r.POST("/devices", a.Middleware("mutate"), a.createDevice)
	r.GET("/devices", a.Middleware("read"), a.listDevices)
	r.GET("/devices/:device_id", a.Middleware("read"), a.getDevice)
	r.PATCH("/devices/:device_id", a.Middleware("mutate"), a.patchDevice)
	r.POST("/devices/:device_id/activate", a.Middleware("mutate"), a.lifecycle("ACTIVE"))
	r.POST("/devices/:device_id/suspend", a.Middleware("mutate"), a.lifecycle("SUSPENDED"))
	r.POST("/devices/:device_id/decommission", a.Middleware("mutate"), a.lifecycle("DECOMMISSIONED"))
	r.GET("/capabilities", a.Middleware("read"), a.allCapabilities)
	r.GET("/devices/:device_id/capabilities", a.Middleware("read"), a.deviceCapabilities)
	r.PUT("/devices/:device_id/capabilities/:capability_id", a.Middleware("mutate"), a.putCapability)
	r.DELETE("/devices/:device_id/capabilities/:capability_id", a.Middleware("mutate"), a.removeCapability)
	r.POST("/devices/:device_id/credentials", a.Middleware("mutate"), a.issueCredential)
	r.GET("/devices/:device_id/credentials", a.Middleware("read"), a.listCredentials)
	r.POST("/devices/:device_id/credentials/:credential_id/revoke", a.Middleware("mutate"), a.revokeCredential)
	r.POST("/devices/:device_id/credentials/rotate", a.Middleware("mutate"), a.rotateCredential)
	r.POST("/devices/:device_id/connection-ticket", a.Middleware("mutate"), a.connectionTicket)
	r.GET("/devices/:device_id/twin", a.Middleware("read"), a.getTwin)
	r.GET("/twins", a.Middleware("read"), a.listTwins)
	r.GET("/audit-events", a.Middleware("audit"), a.listAudit)
	r.POST("/dashboard-ticket", a.Middleware("read"), a.dashboardTicket)
	r.POST("/admin/projections/redis/rebuild", a.Middleware("admin_retry"), a.rebuildRedisProjection)
	r.GET("/admin/outbox/status", a.Middleware("admin_retry"), a.outboxStatus)
	r.POST("/admin/outbox/:outbox_id/retry", a.Middleware("admin_retry"), a.retryOutbox)
}

func (a *RegistryAPI) outboxStatus(c *gin.Context) {
	p, _ := Principal(c)
	tenant := p.TenantID
	if p.Role == auth.PlatformAdmin {
		tenant = c.Query("tenant_id")
	}
	v, err := a.store.OutboxStatus(c.Request.Context(), tenant)
	if err != nil {
		registryError(c, err)
		return
	}
	result := gin.H{"durable": v}
	if a.outboxRelay != nil {
		result["relay"] = a.outboxRelay.Status()
	}
	apiData(c, http.StatusOK, result)
}
func (a *RegistryAPI) retryOutbox(c *gin.Context) {
	p, _ := Principal(c)
	tenant := p.TenantID
	if p.Role == auth.PlatformAdmin {
		tenant = c.Query("tenant_id")
	}
	if err := a.store.RetryFailedOutbox(c.Request.Context(), tenant, c.Param("outbox_id"), p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	apiData(c, http.StatusAccepted, gin.H{"outbox_id": c.Param("outbox_id"), "status": "PENDING"})
}

func (a *RegistryAPI) rebuildRedisProjection(c *gin.Context) {
	principal, _ := Principal(c)
	var in struct {
		TenantID  string `json:"tenant_id"`
		DeviceID  string `json:"device_id"`
		BatchSize int    `json:"batch_size"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		apiError(c, http.StatusBadRequest, "INVALID_REQUEST", "A valid JSON rebuild request is required")
		return
	}
	if principal.Role != auth.PlatformAdmin {
		if in.TenantID != "" && in.TenantID != principal.TenantID {
			apiError(c, http.StatusForbidden, "FORBIDDEN", "Tenant scope is not permitted")
			return
		}
		in.TenantID = principal.TenantID
	}
	if in.DeviceID != "" && in.TenantID == "" {
		apiError(c, http.StatusBadRequest, "TENANT_REQUIRED", "Device rebuild requires tenant scope")
		return
	}
	if in.BatchSize != 0 && (in.BatchSize < 1 || in.BatchSize > 1000) {
		apiError(c, http.StatusBadRequest, "INVALID_REQUEST", "batch_size must be between 1 and 1000")
		return
	}
	if a.projectionRebuilder == nil {
		apiError(c, http.StatusServiceUnavailable, "PROJECTION_REBUILD_UNAVAILABLE", "Projection rebuild is unavailable")
		return
	}
	report, err := a.projectionRebuilder.Rebuild(c.Request.Context(), in.TenantID, in.DeviceID, in.BatchSize)
	if err != nil {
		apiError(c, http.StatusServiceUnavailable, "PROJECTION_REBUILD_FAILED", "Projection rebuild failed")
		return
	}
	if in.TenantID != "" {
		_ = a.store.Audit(c.Request.Context(), in.TenantID, principal.APIKeyID, "REDIS_PROJECTION_REBUILT", "projection", in.DeviceID, RequestID(c), "SUCCESS")
	}
	apiData(c, http.StatusOK, report)
}

func operatorRole(value string) (auth.Role, bool) {
	role := auth.Role(value)
	switch role {
	case auth.PlatformAdmin, auth.TenantAdmin, auth.Operator, auth.Viewer:
		return role, true
	default:
		return "", false
	}
}

func canIssueOperatorRole(principal auth.OperatorPrincipal, tenant *string, role auth.Role) bool {
	if principal.Role == auth.PlatformAdmin {
		return (role == auth.PlatformAdmin && tenant == nil) || (role != auth.PlatformAdmin && tenant != nil && *tenant != "")
	}
	return principal.Role == auth.TenantAdmin && tenant != nil && *tenant == principal.TenantID && (role == auth.Operator || role == auth.Viewer)
}

func canManageOperatorKey(principal auth.OperatorPrincipal, target registry.OperatorKeyMetadata) bool {
	if principal.Role == auth.PlatformAdmin {
		return true
	}
	if principal.Role != auth.TenantAdmin || target.TenantID == nil || *target.TenantID != principal.TenantID {
		return false
	}
	return target.Role == string(auth.Operator) || target.Role == string(auth.Viewer) || target.APIKeyID == principal.APIKeyID
}

func (a *RegistryAPI) issueOperatorKey(c *gin.Context) {
	principal, _ := Principal(c)
	var in struct {
		TenantID  string     `json:"tenant_id"`
		Name      string     `json:"name"`
		Role      string     `json:"role"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if c.ShouldBindJSON(&in) != nil || strings.TrimSpace(in.Name) == "" {
		apiError(c, 400, "INVALID_REQUEST", "name and a valid role are required")
		return
	}
	role, ok := operatorRole(in.Role)
	if !ok {
		apiError(c, 400, "INVALID_REQUEST", "role is not supported")
		return
	}
	var tenant *string
	if principal.Role == auth.TenantAdmin {
		if in.TenantID != "" && in.TenantID != principal.TenantID {
			apiError(c, 404, "NOT_FOUND", "Resource was not found")
			return
		}
		value := principal.TenantID
		tenant = &value
	} else if in.TenantID != "" {
		value := in.TenantID
		tenant = &value
	}
	if !canIssueOperatorRole(principal, tenant, role) {
		apiError(c, 403, "FORBIDDEN", "Role or tenant scope escalation is not permitted")
		return
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()) {
		apiError(c, 400, "INVALID_REQUEST", "expires_at must be in the future")
		return
	}
	scope := "GLOBAL"
	if tenant != nil {
		scope = *tenant
	}
	guard, proceed := beginIdempotency(c, a.store, scope, "issue_operator_key", in, true)
	if !proceed {
		return
	}
	defer guard.Abort()
	metadata, secret, err := a.store.IssueOperatorKey(c, tenant, strings.TrimSpace(in.Name), role, in.ExpiresAt, principal.APIKeyID, RequestID(c))
	if err != nil {
		registryError(c, err)
		return
	}
	data := gin.H{"api_key": metadata, "secret": secret}
	if !guard.Complete(c, http.StatusCreated, gin.H{"api_key": metadata}) {
		return
	}
	apiData(c, http.StatusCreated, data)
}

func (a *RegistryAPI) listOperatorKeys(c *gin.Context) {
	principal, _ := Principal(c)
	var tenant *string
	if principal.Role == auth.TenantAdmin {
		value := principal.TenantID
		tenant = &value
	} else if requested := strings.TrimSpace(c.Query("tenant_id")); requested != "" {
		tenant = &requested
	}
	scope := "GLOBAL"
	if tenant != nil {
		scope = *tenant
	}
	limit, err := strictLimit(c, 50, 100)
	if err != nil {
		return
	}
	cursor, err := requestedCursor(c, "operator_keys", scope)
	if err != nil {
		return
	}
	keys, err := a.store.ListOperatorKeysPage(c, tenant, limit+1, cursor)
	if err != nil {
		registryError(c, err)
		return
	}
	hasMore := len(keys) > limit
	if hasMore {
		keys = keys[:limit]
	}
	last := ""
	if len(keys) > 0 {
		last = keys[len(keys)-1].APIKeyID
	}
	apiData(c, http.StatusOK, collection(keys, "operator_keys", scope, last, hasMore))
}

func (a *RegistryAPI) revokeOperatorKey(c *gin.Context) {
	principal, _ := Principal(c)
	target, err := a.store.GetOperatorKey(c, c.Param("api_key_id"))
	if err != nil {
		registryError(c, err)
		return
	}
	if !canManageOperatorKey(principal, target) {
		apiError(c, 404, "NOT_FOUND", "Resource was not found")
		return
	}
	if err = a.store.RevokeOperatorKey(c, target.APIKeyID, principal.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	apiData(c, http.StatusOK, gin.H{"api_key_id": target.APIKeyID, "status": "REVOKED"})
}

func (a *RegistryAPI) rotateOperatorKey(c *gin.Context) {
	principal, _ := Principal(c)
	target, err := a.store.GetOperatorKey(c, c.Param("api_key_id"))
	if err != nil {
		registryError(c, err)
		return
	}
	if !canManageOperatorKey(principal, target) {
		apiError(c, 404, "NOT_FOUND", "Resource was not found")
		return
	}
	scope := "GLOBAL"
	if target.TenantID != nil {
		scope = *target.TenantID
	}
	guard, proceed := beginIdempotency(c, a.store, scope, "rotate_operator_key:"+target.APIKeyID, gin.H{"api_key_id": target.APIKeyID}, true)
	if !proceed {
		return
	}
	defer guard.Abort()
	metadata, secret, err := a.store.RotateOperatorKey(c, target.APIKeyID, principal.APIKeyID, RequestID(c))
	if err != nil {
		registryError(c, err)
		return
	}
	data := gin.H{"api_key": metadata, "secret": secret}
	if !guard.Complete(c, http.StatusCreated, gin.H{"api_key": metadata}) {
		return
	}
	apiData(c, http.StatusCreated, data)
}

func (a *RegistryAPI) me(c *gin.Context) {
	p, _ := Principal(c)
	data := gin.H{"principal_id": p.APIKeyID, "role": p.Role, "scope": "TENANT", "tenant_id": p.TenantID, "permissions": auth.PermissionNames(p.Role)}
	if p.Role == auth.PlatformAdmin {
		data["scope"] = "GLOBAL"
		delete(data, "tenant_id")
		if tenant, ok := tenantFor(c); ok {
			data["selected_tenant_id"] = tenant
		}
	}
	apiData(c, http.StatusOK, data)
}

func (a *RegistryAPI) createTenant(c *gin.Context) {
	p, _ := Principal(c)
	if p.Role != auth.PlatformAdmin {
		apiError(c, 403, "FORBIDDEN", "Only platform admins create tenants")
		return
	}
	var in struct {
		TenantID    string          `json:"tenant_id"`
		DisplayName string          `json:"display_name"`
		Metadata    json.RawMessage `json:"metadata"`
	}
	if c.ShouldBindJSON(&in) != nil || in.TenantID == "" || in.DisplayName == "" {
		apiError(c, 400, "INVALID_REQUEST", "tenant_id and display_name are required")
		return
	}
	guard, proceed := beginIdempotency(c, a.store, in.TenantID, "create_tenant", in, false)
	if !proceed {
		return
	}
	defer guard.Abort()
	t := registry.Tenant{TenantID: in.TenantID, DisplayName: in.DisplayName, Status: "ACTIVE", Metadata: jsonOrEmptyRaw(in.Metadata)}
	if err := a.store.CreateTenant(c, t, p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	if !guard.Complete(c, http.StatusCreated, t) {
		return
	}
	apiData(c, http.StatusCreated, t)
}
func (a *RegistryAPI) getTenant(c *gin.Context) {
	p, _ := Principal(c)
	id := c.Param("tenant_id")
	if p.Role != auth.PlatformAdmin && p.TenantID != id {
		_ = a.store.Audit(c, p.TenantID, p.APIKeyID, "CROSS_TENANT_ACCESS_DENIED", "tenant", id, RequestID(c), "DENIED")
		apiError(c, 404, "NOT_FOUND", "Resource was not found")
		return
	}
	v, err := a.store.GetTenant(c, id)
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, v)
}
func (a *RegistryAPI) patchTenant(c *gin.Context) {
	p, _ := Principal(c)
	if p.Role != auth.PlatformAdmin {
		apiError(c, 403, "FORBIDDEN", "Only platform admins change tenant lifecycle")
		return
	}
	var in struct {
		Status string `json:"status"`
	}
	if c.ShouldBindJSON(&in) != nil {
		apiError(c, 400, "INVALID_REQUEST", "status is required")
		return
	}
	if err := a.store.SetTenantStatus(c, c.Param("tenant_id"), in.Status, p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	if a.lifecycleHook != nil {
		a.lifecycleHook(c.Param("tenant_id"), "", in.Status)
	}
	apiData(c, 200, gin.H{"tenant_id": c.Param("tenant_id"), "status": in.Status})
}
func jsonOrEmptyRaw(v json.RawMessage) []byte {
	if len(v) == 0 {
		return []byte(`{}`)
	}
	return v
}
func (a *RegistryAPI) createProject(c *gin.Context) {
	tenant, ok := tenantFor(c)
	if !ok {
		apiError(c, 400, "TENANT_REQUIRED", "Tenant scope is required")
		return
	}
	p, _ := Principal(c)
	var in struct {
		Name        string          `json:"name"`
		Description *string         `json:"description"`
		Metadata    json.RawMessage `json:"metadata"`
	}
	if c.ShouldBindJSON(&in) != nil || in.Name == "" {
		apiError(c, 400, "INVALID_REQUEST", "name is required")
		return
	}
	guard, proceed := beginIdempotency(c, a.store, tenant, "create_project", in, false)
	if !proceed {
		return
	}
	defer guard.Abort()
	v := registry.Project{ProjectID: auth.NewID(), TenantID: tenant, Name: in.Name, Description: in.Description, Status: "ACTIVE", Metadata: jsonOrEmptyRaw(in.Metadata)}
	if err := a.store.CreateProject(c, v, p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	if !guard.Complete(c, http.StatusCreated, v) {
		return
	}
	apiData(c, http.StatusCreated, v)
}
func (a *RegistryAPI) listProjects(c *gin.Context) {
	tenant, ok := tenantFor(c)
	if !ok {
		apiError(c, 400, "TENANT_REQUIRED", "Tenant scope is required")
		return
	}
	limit, err := strictLimit(c, 50, 100)
	if err != nil {
		return
	}
	cursor, err := requestedCursor(c, "projects", tenant)
	if err != nil {
		return
	}
	v, err := a.store.ListProjectsPage(c, tenant, limit+1, cursor)
	if err != nil {
		registryError(c, err)
		return
	}
	hasMore := len(v) > limit
	if hasMore {
		v = v[:limit]
	}
	last := ""
	if len(v) > 0 {
		last = v[len(v)-1].ProjectID
	}
	apiData(c, 200, collection(v, "projects", tenant, last, hasMore))
}
func (a *RegistryAPI) getProject(c *gin.Context) {
	tenant, ok := tenantFor(c)
	if !ok {
		apiError(c, 400, "TENANT_REQUIRED", "Tenant scope is required")
		return
	}
	v, err := a.store.GetProject(c, tenant, c.Param("project_id"))
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, v)
}
func (a *RegistryAPI) patchProject(c *gin.Context) {
	tenant, ok := tenantFor(c)
	if !ok {
		apiError(c, 400, "TENANT_REQUIRED", "Tenant scope is required")
		return
	}
	p, _ := Principal(c)
	var in struct {
		Name        *string         `json:"name"`
		Description *string         `json:"description"`
		Status      *string         `json:"status"`
		Metadata    json.RawMessage `json:"metadata"`
	}
	if c.ShouldBindJSON(&in) != nil {
		apiError(c, 400, "INVALID_REQUEST", "A valid project update is required")
		return
	}
	if err := a.store.UpdateProject(c, tenant, c.Param("project_id"), in.Name, in.Description, in.Status, in.Metadata, p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	v, err := a.store.GetProject(c, tenant, c.Param("project_id"))
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, v)
}
func (a *RegistryAPI) createDevice(c *gin.Context) {
	tenant, ok := tenantFor(c)
	if !ok {
		apiError(c, 400, "TENANT_REQUIRED", "Tenant scope is required")
		return
	}
	p, _ := Principal(c)
	var in struct {
		DeviceID     string          `json:"device_id"`
		ProjectID    *string         `json:"project_id"`
		DeviceTypeID string          `json:"device_type_id"`
		DisplayName  string          `json:"display_name"`
		Metadata     json.RawMessage `json:"metadata"`
	}
	if c.ShouldBindJSON(&in) != nil || in.DeviceID == "" || in.DeviceTypeID == "" || in.DisplayName == "" {
		apiError(c, 400, "INVALID_REQUEST", "device_id, device_type_id and display_name are required")
		return
	}
	guard, proceed := beginIdempotency(c, a.store, tenant, "create_device", in, false)
	if !proceed {
		return
	}
	defer guard.Abort()
	v := registry.Device{TenantID: tenant, DeviceID: in.DeviceID, ProjectID: in.ProjectID, DeviceTypeID: in.DeviceTypeID, DisplayName: in.DisplayName, LifecycleStatus: "REGISTERED", Metadata: jsonOrEmptyRaw(in.Metadata)}
	if err := a.store.CreateDevice(c, v, p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	if !guard.Complete(c, http.StatusCreated, v) {
		return
	}
	apiData(c, http.StatusCreated, v)
}
func (a *RegistryAPI) listDevices(c *gin.Context) {
	tenant, ok := tenantFor(c)
	if !ok {
		apiError(c, 400, "TENANT_REQUIRED", "Tenant scope is required")
		return
	}
	limit, err := strictLimit(c, 50, 100)
	if err != nil {
		return
	}
	cursor, err := requestedCursor(c, "devices", tenant)
	if err != nil {
		return
	}
	v, err := a.store.ListDevices(c, tenant, limit+1, cursor, c.Query("project_id"), c.Query("device_type"), c.Query("lifecycle_status"), c.Query("capability"))
	if err != nil {
		registryError(c, err)
		return
	}
	hasMore := len(v) > limit
	if hasMore {
		v = v[:limit]
	}
	last := ""
	if len(v) > 0 {
		last = v[len(v)-1].DeviceID
	}
	apiData(c, 200, collection(v, "devices", tenant, last, hasMore))
}
func (a *RegistryAPI) getDevice(c *gin.Context) {
	tenant, ok := tenantFor(c)
	if !ok {
		return
	}
	v, err := a.store.GetDevice(c, tenant, c.Param("device_id"))
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, v)
}
func (a *RegistryAPI) patchDevice(c *gin.Context) {
	tenant, ok := tenantFor(c)
	if !ok {
		apiError(c, 400, "TENANT_REQUIRED", "Tenant scope is required")
		return
	}
	p, _ := Principal(c)
	var in struct {
		DisplayName     *string         `json:"display_name"`
		FirmwareVersion *string         `json:"firmware_version"`
		SoftwareVersion *string         `json:"software_version"`
		ModelVersion    *string         `json:"model_version"`
		Metadata        json.RawMessage `json:"metadata"`
	}
	if c.ShouldBindJSON(&in) != nil {
		apiError(c, 400, "INVALID_REQUEST", "A valid device update is required")
		return
	}
	if err := a.store.UpdateDevice(c, tenant, c.Param("device_id"), in.DisplayName, in.FirmwareVersion, in.SoftwareVersion, in.ModelVersion, in.Metadata, p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	v, err := a.store.GetDevice(c, tenant, c.Param("device_id"))
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, v)
}
func (a *RegistryAPI) lifecycle(next string) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := tenantFor(c)
		if !ok {
			return
		}
		p, _ := Principal(c)
		if err := a.store.SetLifecycle(c, tenant, c.Param("device_id"), next, p.APIKeyID, RequestID(c)); err != nil {
			registryError(c, err)
			return
		}
		if a.lifecycleHook != nil {
			a.lifecycleHook(tenant, c.Param("device_id"), next)
		}
		apiData(c, 200, gin.H{"device_id": c.Param("device_id"), "lifecycle_status": next})
	}
}
func (a *RegistryAPI) allCapabilities(c *gin.Context) {
	v, err := a.store.AllCapabilities(c)
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, v)
}
func (a *RegistryAPI) deviceCapabilities(c *gin.Context) {
	tenant, _ := tenantFor(c)
	v, err := a.store.ListCapabilities(c, tenant, c.Param("device_id"))
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, v)
}
func (a *RegistryAPI) putCapability(c *gin.Context) {
	tenant, _ := tenantFor(c)
	p, _ := Principal(c)
	var in struct {
		Configuration json.RawMessage `json:"configuration"`
	}
	_ = c.ShouldBindJSON(&in)
	if err := a.store.PutCapability(c, tenant, c.Param("device_id"), c.Param("capability_id"), jsonOrEmptyRaw(in.Configuration), p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, gin.H{"enabled": true})
}
func (a *RegistryAPI) removeCapability(c *gin.Context) {
	tenant, _ := tenantFor(c)
	p, _ := Principal(c)
	if err := a.store.RemoveCapability(c, tenant, c.Param("device_id"), c.Param("capability_id"), p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, gin.H{"enabled": false})
}
func (a *RegistryAPI) issueCredential(c *gin.Context) {
	tenant, _ := tenantFor(c)
	p, _ := Principal(c)
	request := gin.H{"device_id": c.Param("device_id")}
	guard, proceed := beginIdempotency(c, a.store, tenant, "issue_device_credential:"+c.Param("device_id"), request, true)
	if !proceed {
		return
	}
	defer guard.Abort()
	meta, raw, err := a.store.IssueCredential(c, tenant, c.Param("device_id"), p.APIKeyID, RequestID(c), nil)
	if err != nil {
		registryError(c, err)
		return
	}
	data := gin.H{"credential": meta, "secret": raw}
	if !guard.Complete(c, http.StatusCreated, gin.H{"credential": meta}) {
		return
	}
	apiData(c, http.StatusCreated, data)
}
func (a *RegistryAPI) listCredentials(c *gin.Context) {
	tenant, _ := tenantFor(c)
	device := c.Param("device_id")
	scope := tenant + ":" + device
	limit, err := strictLimit(c, 50, 100)
	if err != nil {
		return
	}
	cursor, err := requestedCursor(c, "credentials", scope)
	if err != nil {
		return
	}
	v, err := a.store.ListCredentialsPage(c, tenant, device, limit+1, cursor)
	if err != nil {
		registryError(c, err)
		return
	}
	hasMore := len(v) > limit
	if hasMore {
		v = v[:limit]
	}
	last := ""
	if len(v) > 0 {
		last = v[len(v)-1].CredentialID
	}
	apiData(c, 200, collection(v, "credentials", scope, last, hasMore))
}
func (a *RegistryAPI) revokeCredential(c *gin.Context) {
	tenant, _ := tenantFor(c)
	p, _ := Principal(c)
	if err := a.store.RevokeCredential(c, tenant, c.Param("device_id"), c.Param("credential_id"), p.APIKeyID, RequestID(c)); err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, gin.H{"status": "REVOKED"})
}
func (a *RegistryAPI) rotateCredential(c *gin.Context) {
	tenant, _ := tenantFor(c)
	p, _ := Principal(c)
	var in struct {
		CredentialID string `json:"credential_id"`
	}
	if c.ShouldBindJSON(&in) != nil || in.CredentialID == "" {
		apiError(c, 400, "INVALID_REQUEST", "credential_id is required")
		return
	}
	guard, proceed := beginIdempotency(c, a.store, tenant, "rotate_device_credential:"+c.Param("device_id"), in, true)
	if !proceed {
		return
	}
	defer guard.Abort()
	meta, raw, err := a.store.RotateCredential(c, tenant, c.Param("device_id"), in.CredentialID, p.APIKeyID, RequestID(c))
	if err != nil {
		registryError(c, err)
		return
	}
	data := gin.H{"credential": meta, "secret": raw}
	if !guard.Complete(c, http.StatusCreated, gin.H{"credential": meta}) {
		return
	}
	apiData(c, http.StatusCreated, data)
}
func (a *RegistryAPI) connectionTicket(c *gin.Context) {
	tenant, _ := tenantFor(c)
	credentials, err := a.store.ListCredentials(c, tenant, c.Param("device_id"))
	if err != nil || len(credentials) == 0 {
		registryError(c, repository.ErrNotFound)
		return
	}
	active := ""
	for _, v := range credentials {
		if v.Status == "ACTIVE" {
			active = v.CredentialID
			break
		}
	}
	if active == "" {
		registryError(c, repository.ErrNotFound)
		return
	}
	ticket, err := a.store.CreateTicket(c, tenant, c.Param("device_id"), active, a.ticketTTL)
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 201, gin.H{"ticket": ticket, "expires_in_seconds": int(a.ticketTTL.Seconds())})
}

func connectivity(lastSeen string, stale, offline time.Duration) (string, *time.Time) {
	if lastSeen == "" {
		return "NEVER_CONNECTED", nil
	}
	ms, err := strconv.ParseInt(lastSeen, 10, 64)
	if err != nil {
		return "NEVER_CONNECTED", nil
	}
	t := time.UnixMilli(ms).UTC()
	age := time.Since(t)
	if age > offline {
		return "OFFLINE", &t
	}
	if age > stale {
		return "STALE", &t
	}
	return "ONLINE", &t
}
func (a *RegistryAPI) twin(ctx context.Context, tenant, id string) (gin.H, error) {
	device, err := a.store.GetDevice(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	caps, err := a.store.ListCapabilities(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	key := "polaris:twin:" + tenant + ":" + id
	state, err := a.redis.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	status, last := connectivity(state["last_seen_at"], a.staleAfter, a.offlineAfter)
	var reported interface{}
	if raw := state["reported_state"]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &reported)
	}
	components := map[string]interface{}{}
	for field, raw := range state {
		if strings.HasPrefix(field, "component:") {
			var component interface{}
			if json.Unmarshal([]byte(raw), &component) == nil {
				components[strings.TrimPrefix(field, "component:")] = component
			}
		}
	}
	return gin.H{"tenant_id": tenant, "device_id": id, "device": device, "capabilities": caps, "reported_state": reported, "components": components, "desired_state": nil, "connectivity": gin.H{"status": status, "last_seen_at": last}}, nil
}
func (a *RegistryAPI) hydrateTwins(ctx context.Context, tenant string, devices []registry.Device) ([]gin.H, error) {
	ids := make([]string, len(devices))
	for i, d := range devices {
		ids[i] = d.DeviceID
	}
	caps, err := a.store.ListCapabilitiesForDevices(ctx, tenant, ids)
	if err != nil {
		return nil, err
	}
	pipe := a.redis.Pipeline()
	commands := make([]*redis.MapStringStringCmd, len(devices))
	for i, d := range devices {
		commands[i] = pipe.HGetAll(ctx, "polaris:twin:"+tenant+":"+d.DeviceID)
	}
	if _, err = pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, err
	}
	out := make([]gin.H, 0, len(devices))
	for i, d := range devices {
		state, readErr := commands[i].Result()
		if readErr != nil && readErr != redis.Nil {
			return nil, readErr
		}
		status, last := connectivity(state["last_seen_at"], a.staleAfter, a.offlineAfter)
		var reported interface{}
		if raw := state["reported_state"]; raw != "" {
			_ = json.Unmarshal([]byte(raw), &reported)
		}
		components := map[string]interface{}{}
		for field, raw := range state {
			if strings.HasPrefix(field, "component:") {
				var component interface{}
				if json.Unmarshal([]byte(raw), &component) == nil {
					components[strings.TrimPrefix(field, "component:")] = component
				}
			}
		}
		out = append(out, gin.H{"tenant_id": tenant, "device_id": d.DeviceID, "device": d, "capabilities": caps[d.DeviceID], "reported_state": reported, "components": components, "desired_state": nil, "connectivity": gin.H{"status": status, "last_seen_at": last}})
	}
	return out, nil
}
func (a *RegistryAPI) getTwin(c *gin.Context) {
	tenant, _ := tenantFor(c)
	v, err := a.twin(c, tenant, c.Param("device_id"))
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 200, v)
}
func (a *RegistryAPI) listTwins(c *gin.Context) {
	tenant, _ := tenantFor(c)
	limit, err := strictLimit(c, 50, 100)
	if err != nil {
		return
	}
	cursor, err := requestedCursor(c, "twins", tenant)
	if err != nil {
		return
	}
	filter := c.Query("connectivity_status")
	out := []gin.H{}
	hasMore := false
	scanned := 0
	const scanBudget = 1000
	for scanned < scanBudget {
		devices, e := a.store.ListDevices(c, tenant, 100, cursor, c.Query("project_id"), c.Query("device_type"), c.Query("lifecycle_status"), c.Query("capability"))
		if e != nil {
			registryError(c, e)
			return
		}
		if len(devices) == 0 {
			break
		}
		twins, e := a.hydrateTwins(c, tenant, devices)
		if e != nil {
			registryError(c, e)
			return
		}
		for i, v := range twins {
			if filter == "" || v["connectivity"].(gin.H)["status"] == filter {
				if len(out) == limit {
					hasMore = true
					break
				}
				out = append(out, v)
			}
			cursor = devices[i].DeviceID
			scanned++
			if scanned >= scanBudget {
				hasMore = true
				break
			}
		}
		if hasMore || len(devices) < 100 {
			break
		}
	}
	apiData(c, 200, collection(out, "twins", tenant, cursor, hasMore))
}
func (a *RegistryAPI) listAudit(c *gin.Context) {
	tenant, _ := tenantFor(c)
	limit, err := strictLimit(c, 50, 100)
	if err != nil {
		return
	}
	cursor, err := requestedCursor(c, "audit", tenant)
	if err != nil {
		return
	}
	v, err := a.store.ListAuditPage(c, tenant, limit+1, cursor)
	if err != nil {
		registryError(c, err)
		return
	}
	hasMore := len(v) > limit
	if hasMore {
		v = v[:limit]
	}
	last := ""
	if len(v) > 0 {
		last = auditCursor(v[len(v)-1])
	}
	apiData(c, 200, collection(v, "audit", tenant, last, hasMore))
}
func (a *RegistryAPI) dashboardTicket(c *gin.Context) {
	p, _ := Principal(c)
	tenant, _ := tenantFor(c)
	ticket, err := a.store.CreateOperatorTicket(c, p, tenant, a.ticketTTL)
	if err != nil {
		registryError(c, err)
		return
	}
	apiData(c, 201, gin.H{"ticket": ticket, "expires_in_seconds": int(a.ticketTTL.Seconds())})
}
