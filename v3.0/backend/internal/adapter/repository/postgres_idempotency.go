package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type IdempotencyResult struct {
	ResponseStatus int
	ResponseBody   json.RawMessage
}

func (s *RegistryStore) BeginIdempotency(ctx context.Context, principal, tenant, operation, key, fingerprint string, ttl time.Duration) (bool, IdempotencyResult, error) {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		tx, err := s.DB.BeginTxx(ctx, nil)
		if err != nil {
			return false, IdempotencyResult{}, err
		}
		_, _ = tx.ExecContext(ctx, `DELETE FROM idempotency_records WHERE principal_id=$1 AND tenant_scope=$2 AND operation=$3 AND idempotency_key=$4 AND expires_at<=NOW()`, principal, tenant, operation, key)
		result, err := tx.ExecContext(ctx, `INSERT INTO idempotency_records(principal_id,tenant_scope,operation,idempotency_key,request_fingerprint,status,expires_at) VALUES($1,$2,$3,$4,$5,'IN_PROGRESS',NOW()+$6::interval) ON CONFLICT DO NOTHING`, principal, tenant, operation, key, fingerprint, ttl.String())
		if err != nil {
			tx.Rollback()
			return false, IdempotencyResult{}, err
		}
		if n, _ := result.RowsAffected(); n == 1 {
			if err = tx.Commit(); err != nil {
				return false, IdempotencyResult{}, err
			}
			return true, IdempotencyResult{}, nil
		}
		var storedFingerprint, status string
		var responseStatus sql.NullInt64
		var responseBody []byte
		var secret bool
		err = tx.QueryRowxContext(ctx, `SELECT request_fingerprint,status,response_status,response_body,secret_response FROM idempotency_records WHERE principal_id=$1 AND tenant_scope=$2 AND operation=$3 AND idempotency_key=$4`, principal, tenant, operation, key).Scan(&storedFingerprint, &status, &responseStatus, &responseBody, &secret)
		tx.Rollback()
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return false, IdempotencyResult{}, err
		}
		if storedFingerprint != fingerprint {
			return false, IdempotencyResult{}, ErrIdempotencyConflict
		}
		if status == "COMPLETED" {
			if secret {
				return false, IdempotencyResult{}, ErrSecretReplay
			}
			return false, IdempotencyResult{ResponseStatus: int(responseStatus.Int64), ResponseBody: responseBody}, nil
		}
		if time.Now().After(deadline) {
			return false, IdempotencyResult{}, ErrIdempotencyInProgress
		}
		select {
		case <-ctx.Done():
			return false, IdempotencyResult{}, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *RegistryStore) CompleteIdempotency(ctx context.Context, principal, tenant, operation, key string, status int, body any, secret bool) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	result, err := s.DB.ExecContext(ctx, `UPDATE idempotency_records SET status='COMPLETED',response_status=$5,response_body=$6,secret_response=$7 WHERE principal_id=$1 AND tenant_scope=$2 AND operation=$3 AND idempotency_key=$4 AND status='IN_PROGRESS'`, principal, tenant, operation, key, status, payload, secret)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *RegistryStore) AbortIdempotency(ctx context.Context, principal, tenant, operation, key string) {
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM idempotency_records WHERE principal_id=$1 AND tenant_scope=$2 AND operation=$3 AND idempotency_key=$4 AND status='IN_PROGRESS'`, principal, tenant, operation, key)
}
