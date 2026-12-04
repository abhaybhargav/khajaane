package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var dynamicPath = regexp.MustCompile(`^[A-Za-z0-9_-]+/creds/[A-Za-z0-9_-]+$`)
var leaseSuffix = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var vaultRequestID = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

type postgresOperation struct {
	DSN        string
	SQL        string
	Parameters []string
	MaxRows    int
	connection *pgx.ConnConfig
}

func (p *postgresOperation) validate(allowDemo bool) error {
	u, err := url.Parse(p.DSN)
	if err != nil || u.Scheme != "postgres" || u.Hostname() == "" || strings.Contains(u.Host, ",") ||
		u.User != nil || len(u.Path) < 2 || u.Fragment != "" || strings.TrimSpace(p.SQL) == "" ||
		p.MaxRows < 1 || p.MaxRows > 1000 || len(p.Parameters) > 32 {
		return errors.New("invalid PostgreSQL configuration")
	}
	options, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(options) != 1 || len(options["sslmode"]) != 1 {
		return errors.New("configure only PostgreSQL sslmode in the DSN")
	}
	mode := options.Get("sslmode")
	if mode != "verify-full" && !(allowDemo && mode == "disable") {
		return errors.New("PostgreSQL requires sslmode=verify-full")
	}
	seen := make(map[string]bool, len(p.Parameters))
	for _, name := range p.Parameters {
		if !identifier.MatchString(name) || seen[name] {
			return errors.New("invalid PostgreSQL parameter")
		}
		seen[name] = true
	}
	// Supply placeholders at parse time so the driver never looks up this
	// account's database credentials in the environment or a password file.
	u.User = url.UserPassword("broker-placeholder", "broker-placeholder")
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return err
	}
	cfg.Fallbacks = nil
	cfg.ConnectTimeout = 4 * time.Second
	cfg.RuntimeParams = map[string]string{"application_name": "credential-broker", "statement_timeout": "5000"}
	p.connection = cfg
	return nil
}

type postgresLease struct {
	RequestID string `json:"request_id"`
	ID        string `json:"lease_id"`
	Duration  int    `json:"lease_duration"`
	Data      struct{ Username, Password string }
}

func (e *auditEntry) setVaultRequestID(id string) {
	if vaultRequestID.MatchString(id) {
		e.VaultRequestID = id
	}
}

func (b *broker) invokePostgres(ctx context.Context, op operation, body map[string]any, auth *appRoleAuth, entry *auditEntry) (out result, status int, outcome string) {
	p := op.Postgres
	if len(body) != len(p.Parameters) {
		return result{Error: "invalid database parameters"}, http.StatusBadRequest, "invalid_body"
	}
	args := make([]any, len(p.Parameters))
	for i, name := range p.Parameters {
		value, ok := body[name].(string)
		if !ok || len(value) > 4096 {
			return result{Error: "invalid database parameters"}, http.StatusBadRequest, "invalid_body"
		}
		args[i] = value
	}

	issued := time.Now()
	issueCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	token, err := auth.token(issueCtx, b)
	if err != nil {
		return result{Error: "credential unavailable"}, http.StatusBadGateway, "vault_error"
	}
	var lease postgresLease
	err = b.vaultRequest(issueCtx, http.MethodGet, op.VaultPath, token, nil, &lease)
	auth.invalidateOnDenial(token, err)
	entry.setVaultRequestID(lease.RequestID)
	suffix, valid := strings.CutPrefix(lease.ID, op.VaultPath+"/")
	if valid && leaseSuffix.MatchString(suffix) {
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := b.vaultRequest(cleanup, http.MethodPut, "sys/leases/revoke/"+lease.ID, token, nil, nil); err != nil {
				out, status, outcome = result{Error: "database lease cleanup failed"}, http.StatusBadGateway, "revoke_failed"
			}
		}()
	} else {
		return result{Error: "credential unavailable"}, http.StatusBadGateway, "vault_error"
	}
	deadline := time.Now().Add(7 * time.Second)
	if expires := issued.Add(time.Duration(min(lease.Duration, 30)) * time.Second); expires.Before(deadline) {
		deadline = expires
	}
	if err != nil || lease.Duration <= 0 || lease.Data.Username == "" || lease.Data.Password == "" || time.Until(deadline) < time.Second {
		return result{Error: "credential unavailable"}, http.StatusBadGateway, "vault_error"
	}
	dbCtx, stop := context.WithDeadline(ctx, deadline)
	defer stop()
	rows, err := p.query(dbCtx, lease, args)
	if errors.Is(err, errCredentialEcho) {
		return result{Error: "database response blocked"}, http.StatusBadGateway, "response_blocked"
	}
	if err != nil {
		return result{Error: "database operation failed"}, http.StatusBadGateway, "database_error"
	}
	return result{Status: http.StatusOK, Data: map[string]any{"rows": rows}}, http.StatusOK, "ok"
}

var errCredentialEcho = errors.New("credential in database response")

func (p *postgresOperation) query(ctx context.Context, lease postgresLease, args []any) ([]map[string]any, error) {
	cfg := p.connection.Copy()
	cfg.User, cfg.Password = lease.Data.Username, lease.Data.Password
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, p.SQL, append([]any{pgx.QueryResultFormats{pgx.TextFormatCode}}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fields := rows.FieldDescriptions()
	names := make(map[string]bool, len(fields))
	total := 0
	for _, field := range fields {
		if names[field.Name] {
			return nil, errors.New("duplicate database column")
		}
		names[field.Name] = true
		if echoed(field.Name, lease) {
			return nil, errCredentialEcho
		}
		total += len(field.Name)
	}
	output := make([]map[string]any, 0)
	for rows.Next() {
		if len(output) >= p.MaxRows {
			return nil, errors.New("database row limit exceeded")
		}
		row := make(map[string]any, len(fields))
		total += 16 * len(fields)
		for i, raw := range rows.RawValues() {
			if raw == nil {
				row[fields[i].Name] = nil
				continue
			}
			value := string(raw)
			if echoed(value, lease) {
				return nil, errCredentialEcho
			}
			total += len(fields[i].Name) + len(raw)
			if total > maxPayload {
				return nil, errors.New("database output exceeds limit")
			}
			row[fields[i].Name] = value
		}
		if total > maxPayload {
			return nil, errors.New("database output exceeds limit")
		}
		output = append(output, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The dedicated connection closes the read-only transaction before revocation.
	return output, nil
}

func echoed(value string, lease postgresLease) bool {
	return strings.Contains(value, lease.Data.Username) || strings.Contains(value, lease.Data.Password)
}
