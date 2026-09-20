package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/Akashpg-M/polaris/backend/internal/core/registry"
)

func (s *RegistryStore) IssueOperatorKey(ctx context.Context, tenant *string, name string, role auth.Role, expires *time.Time, actor, requestID string) (registry.OperatorKeyMetadata, string, error) {
	raw, prefix, hash, err := auth.GenerateToken("op")
	if err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	id := auth.NewID()
	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	defer tx.Rollback()
	if tenant != nil {
		var active bool
		if err = tx.GetContext(ctx, &active, `SELECT status='ACTIVE' FROM tenants WHERE tenant_id=$1`, *tenant); errors.Is(err, sql.ErrNoRows) {
			return registry.OperatorKeyMetadata{}, "", ErrNotFound
		}
		if err != nil {
			return registry.OperatorKeyMetadata{}, "", err
		}
		if !active {
			return registry.OperatorKeyMetadata{}, "", ErrForbidden
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,tenant_id,name,token_prefix,token_hash,role,status,expires_at) VALUES($1,$2,$3,$4,$5,$6,'ACTIVE',$7)`, id, tenant, name, prefix, hash, role, expires)
	if err != nil {
		return registry.OperatorKeyMetadata{}, "", mapPQ(err)
	}
	scope := ""
	if tenant != nil {
		scope = *tenant
	}
	if err = insertAuditOutbox(ctx, tx, scope, actor, "OPERATOR_KEY_ISSUED", "operator_api_key", id, requestID, "operator.key.issued.v1", map[string]any{"api_key_id": id, "tenant_id": tenant, "name": name, "role": role, "expires_at": expires}); err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	if err = tx.Commit(); err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	return registry.OperatorKeyMetadata{APIKeyID: id, TenantID: tenant, Name: name, TokenPrefix: prefix, Role: string(role), Status: "ACTIVE", IssuedAt: time.Now().UTC(), ExpiresAt: expires}, raw, nil
}

func (s *RegistryStore) ListOperatorKeys(ctx context.Context, tenant *string) ([]registry.OperatorKeyMetadata, error) {
	result := []registry.OperatorKeyMetadata{}
	if tenant == nil {
		return result, s.DB.SelectContext(ctx, &result, `SELECT api_key_id,tenant_id,name,token_prefix,role,status,issued_at,expires_at,last_used_at,revoked_at FROM operator_api_keys ORDER BY issued_at DESC,api_key_id LIMIT 100`)
	}
	return result, s.DB.SelectContext(ctx, &result, `SELECT api_key_id,tenant_id,name,token_prefix,role,status,issued_at,expires_at,last_used_at,revoked_at FROM operator_api_keys WHERE tenant_id=$1 ORDER BY issued_at DESC,api_key_id LIMIT 100`, *tenant)
}
func (s *RegistryStore) ListOperatorKeysPage(ctx context.Context, tenant *string, limit int, cursor string) ([]registry.OperatorKeyMetadata, error) {
	result := []registry.OperatorKeyMetadata{}
	if tenant == nil {
		return result, s.DB.SelectContext(ctx, &result, `SELECT api_key_id,tenant_id,name,token_prefix,role,status,issued_at,expires_at,last_used_at,revoked_at FROM operator_api_keys WHERE api_key_id>$1 ORDER BY api_key_id LIMIT $2`, cursor, limit)
	}
	return result, s.DB.SelectContext(ctx, &result, `SELECT api_key_id,tenant_id,name,token_prefix,role,status,issued_at,expires_at,last_used_at,revoked_at FROM operator_api_keys WHERE tenant_id=$1 AND api_key_id>$2 ORDER BY api_key_id LIMIT $3`, *tenant, cursor, limit)
}

func (s *RegistryStore) GetOperatorKey(ctx context.Context, id string) (registry.OperatorKeyMetadata, error) {
	var result registry.OperatorKeyMetadata
	err := s.DB.GetContext(ctx, &result, `SELECT api_key_id,tenant_id,name,token_prefix,role,status,issued_at,expires_at,last_used_at,revoked_at FROM operator_api_keys WHERE api_key_id=$1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return result, err
}

func (s *RegistryStore) RevokeOperatorKey(ctx context.Context, id, actor, requestID string) error {
	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var target registry.OperatorKeyMetadata
	if err = tx.GetContext(ctx, &target, `SELECT api_key_id,tenant_id,name,token_prefix,role,status,issued_at,expires_at,last_used_at,revoked_at FROM operator_api_keys WHERE api_key_id=$1 FOR UPDATE`, id); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if target.Status != "ACTIVE" {
		return ErrInvalidTransition
	}
	if _, err = tx.ExecContext(ctx, `UPDATE operator_api_keys SET status='REVOKED',revoked_at=NOW() WHERE api_key_id=$1`, id); err != nil {
		return err
	}
	scope := ""
	if target.TenantID != nil {
		scope = *target.TenantID
	}
	if err = insertAuditOutbox(ctx, tx, scope, actor, "OPERATOR_KEY_REVOKED", "operator_api_key", id, requestID, "operator.key.revoked.v1", map[string]any{"api_key_id": id, "tenant_id": target.TenantID, "role": target.Role}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *RegistryStore) RotateOperatorKey(ctx context.Context, id, actor, requestID string) (registry.OperatorKeyMetadata, string, error) {
	raw, prefix, hash, err := auth.GenerateToken("op")
	if err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	defer tx.Rollback()
	var old registry.OperatorKeyMetadata
	if err = tx.GetContext(ctx, &old, `SELECT api_key_id,tenant_id,name,token_prefix,role,status,issued_at,expires_at,last_used_at,revoked_at FROM operator_api_keys WHERE api_key_id=$1 FOR UPDATE`, id); errors.Is(err, sql.ErrNoRows) {
		return registry.OperatorKeyMetadata{}, "", ErrNotFound
	}
	if err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	if old.Status != "ACTIVE" {
		return registry.OperatorKeyMetadata{}, "", ErrInvalidTransition
	}
	newID := auth.NewID()
	if _, err = tx.ExecContext(ctx, `UPDATE operator_api_keys SET status='REVOKED',revoked_at=NOW() WHERE api_key_id=$1`, id); err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,tenant_id,name,token_prefix,token_hash,role,status,expires_at) VALUES($1,$2,$3,$4,$5,$6,'ACTIVE',$7)`, newID, old.TenantID, old.Name, prefix, hash, old.Role, old.ExpiresAt); err != nil {
		return registry.OperatorKeyMetadata{}, "", mapPQ(err)
	}
	scope := ""
	if old.TenantID != nil {
		scope = *old.TenantID
	}
	if err = insertAuditOutbox(ctx, tx, scope, actor, "OPERATOR_KEY_ROTATED", "operator_api_key", newID, requestID, "operator.key.rotated.v1", map[string]any{"old_api_key_id": id, "api_key_id": newID, "tenant_id": old.TenantID, "role": old.Role}); err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	if err = tx.Commit(); err != nil {
		return registry.OperatorKeyMetadata{}, "", err
	}
	return registry.OperatorKeyMetadata{APIKeyID: newID, TenantID: old.TenantID, Name: old.Name, TokenPrefix: prefix, Role: old.Role, Status: "ACTIVE", IssuedAt: time.Now().UTC(), ExpiresAt: old.ExpiresAt}, raw, nil
}
