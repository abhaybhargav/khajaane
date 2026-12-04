package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"

	bolt "go.etcd.io/bbolt"
)

type broker struct {
	config          config
	vault, upstream *http.Client
	db              *bolt.DB
	slots           chan struct{}
}

type input struct {
	Operation string         `json:"operation"`
	Body      map[string]any `json:"body,omitempty"`
}

type result struct {
	Status int            `json:"status"`
	Data   map[string]any `json:"data,omitempty"`
	Error  string         `json:"error,omitempty"`
}

func (b *broker) serve(w http.ResponseWriter, r *http.Request, role string, auth *appRoleAuth, allowed map[string]bool) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.Header.Get("Origin") != "" || r.Host != "broker" {
		writeResult(w, http.StatusForbidden, result{Error: "invalid broker origin or host"})
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeResult(w, http.StatusUnsupportedMediaType, result{Error: "expected application/json"})
		return
	}
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	default:
		writeResult(w, http.StatusServiceUnavailable, result{Error: "broker busy"})
		return
	}
	var in input
	if err := decode(http.MaxBytesReader(w, r.Body, maxPayload), &in, true); err != nil {
		writeResult(w, http.StatusBadRequest, result{Error: "invalid or oversized request"})
		return
	}
	op, known := b.config.Operations[in.Operation]
	name := in.Operation
	if !known {
		name = "(unknown)"
	}
	entry, err := recordStart(b.db, role, name)
	if err != nil {
		writeResult(w, http.StatusServiceUnavailable, result{Error: "audit storage unavailable"})
		return
	}
	var response result
	var status int
	var outcome string
	switch {
	case !known:
		response, status, outcome = result{Error: "unknown operation"}, http.StatusNotFound, "denied"
	case !allowed[in.Operation]:
		response, status, outcome = result{Error: "operation not permitted"}, http.StatusForbidden, "denied"
	case op.Postgres != nil:
		response, status, outcome = b.invokePostgres(r.Context(), op, in.Body, auth, &entry)
	case op.Method == http.MethodGet && in.Body != nil:
		response, status, outcome = result{Error: "GET operations do not accept a body"}, http.StatusBadRequest, "invalid_body"
	default:
		response, status, outcome = b.invoke(r.Context(), op, in.Body, auth, &entry)
	}
	if err := recordFinish(b.db, entry, outcome); err != nil {
		writeResult(w, http.StatusServiceUnavailable, result{Error: "audit storage unavailable"})
		return
	}
	writeResult(w, status, response)
}

func writeResult(w http.ResponseWriter, status int, response result) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}

func readCredentialFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	raw, err := readBounded(file, 16384)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(raw))
	if token == "" || !safeHeader(token) {
		return "", errors.New("invalid Vault credential file")
	}

	return token, nil
}

func (b *broker) vaultRequest(ctx context.Context, method, path, token string, payload io.Reader, target any) error {
	endpoint := strings.TrimRight(b.config.VaultAddress, "/") + "/v1/" + path
	req, err := http.NewRequestWithContext(ctx, method, endpoint, payload)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.config.VaultNamespace != "" {
		req.Header.Set("X-Vault-Namespace", b.config.VaultNamespace)
	}
	resp, err := b.vault.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if target == nil && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent) {
		return nil
	}
	if resp.StatusCode == http.StatusForbidden {
		return errVaultForbidden
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New("Vault request failed")
	}
	raw, err := readBounded(resp.Body, maxPayload)
	if err != nil {
		return err
	}
	return decode(bytes.NewReader(raw), target, false)
}

func (b *broker) credential(ctx context.Context, op operation, auth *appRoleAuth, entry *auditEntry) (string, error) {
	token, err := auth.token(ctx, b)
	if err != nil {
		return "", err
	}
	var envelope struct {
		RequestID string `json:"request_id"`
		Data      struct{ Data map[string]any }
	}
	if err := b.vaultRequest(ctx, http.MethodGet, op.VaultPath, token, nil, &envelope); err != nil {
		auth.invalidateOnDenial(token, err)
		return "", err
	}
	entry.setVaultRequestID(envelope.RequestID)
	secret, ok := envelope.Data.Data[op.VaultField].(string)
	if !ok || secret == "" || strings.TrimSpace(secret) != secret || len(secret) > 16384 || !safeHeader(secret) {
		return "", errors.New("invalid credential")
	}
	return secret, nil
}

func (b *broker) invoke(ctx context.Context, op operation, body map[string]any, auth *appRoleAuth, entry *auditEntry) (result, int, string) {
	secret, err := b.credential(ctx, op, auth, entry)
	if err != nil {
		return result{Error: "credential unavailable"}, http.StatusBadGateway, "vault_error"
	}
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil || len(raw) > maxPayload {
			return result{Error: "invalid request body"}, http.StatusBadRequest, "invalid_body"
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, op.Method, op.URL, payload)
	if err != nil {
		return result{Error: "upstream unavailable"}, http.StatusBadGateway, "upstream_error"
	}
	req.Header.Set(op.AuthHeader, op.AuthPrefix+secret)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := b.upstream.Do(req)
	if err != nil {
		return result{Error: "upstream unavailable"}, http.StatusBadGateway, "upstream_error"
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result{Status: resp.StatusCode, Error: "upstream rejected the request"}, http.StatusBadGateway, "upstream_rejected"
	}
	out := result{Status: resp.StatusCode}
	if len(op.ResponseFields) == 0 || resp.StatusCode == http.StatusNoContent {
		return out, http.StatusOK, "ok"
	}
	raw, err := readBounded(resp.Body, maxPayload)
	if err != nil {
		return result{Error: "upstream response unavailable"}, http.StatusBadGateway, "response_rejected"
	}
	var object map[string]any
	if err := decode(bytes.NewReader(raw), &object, false); err != nil || object == nil {
		return result{Error: "expected an upstream JSON object"}, http.StatusBadGateway, "response_rejected"
	}
	out.Data = make(map[string]any, len(op.ResponseFields))
	for _, field := range op.ResponseFields {
		if value, ok := object[field]; ok {
			if strings.Contains(field, secret) || containsSecret(value, secret) {
				return result{Error: "upstream response blocked"}, http.StatusBadGateway, "response_blocked"
			}
			out.Data[field] = value
		}
	}
	return out, http.StatusOK, "ok"
}

func containsSecret(value any, secret string) bool {
	switch value := value.(type) {
	case string:
		return strings.Contains(value, secret)
	case json.Number:
		return strings.Contains(string(value), secret)
	case []any:
		for _, item := range value {
			if containsSecret(item, secret) {
				return true
			}
		}
	case map[string]any:
		for key, item := range value {
			if strings.Contains(key, secret) || containsSecret(item, secret) {
				return true
			}
		}
	case bool:
		return strings.Contains(strconv.FormatBool(value), secret)
	case nil:
		return strings.Contains("null", secret)
	}
	return false
}

func readBounded(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("payload too large")
	}
	return data, nil
}
