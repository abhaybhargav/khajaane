package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

type appRoleConfig struct {
	RoleIDFile   string
	SecretIDFile string
	Mount        string
}

func (c *appRoleConfig) valid(state string) bool {
	return c != nil && filepath.IsAbs(c.RoleIDFile) && filepath.IsAbs(c.SecretIDFile) &&
		filepath.Clean(c.RoleIDFile) != filepath.Clean(c.SecretIDFile) &&
		filepath.Clean(c.RoleIDFile) != filepath.Clean(state) &&
		filepath.Clean(c.SecretIDFile) != filepath.Clean(state) &&
		(c.Mount == "" || identifier.MatchString(c.Mount))
}

var errVaultForbidden = errors.New("Vault permission denied")

type appRoleAuth struct {
	config    appRoleConfig
	mu        sync.Mutex
	value     string
	refreshAt time.Time
}

func (a *appRoleAuth) token(ctx context.Context, b *broker) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if time.Now().Before(a.refreshAt) {
		return a.value, nil
	}
	roleID, err := readCredentialFile(a.config.RoleIDFile)
	if err != nil {
		return "", err
	}
	secretID, err := readCredentialFile(a.config.SecretIDFile)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(map[string]string{"role_id": roleID, "secret_id": secretID})
	if err != nil {
		return "", err
	}
	mount := a.config.Mount
	if mount == "" {
		mount = "approle"
	}
	var reply struct {
		Auth struct {
			Token string `json:"client_token"`
			TTL   int    `json:"lease_duration"`
		}
	}
	started := time.Now()
	loginCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := b.vaultRequest(loginCtx, http.MethodPost, "auth/"+mount+"/login", "", bytes.NewReader(payload), &reply); err != nil {
		return "", err
	}
	if reply.Auth.TTL < 45 || reply.Auth.Token == "" || len(reply.Auth.Token) > 16384 || !safeHeader(reply.Auth.Token) {
		return "", errors.New("invalid Vault AppRole login response")
	}
	a.value = reply.Auth.Token
	a.refreshAt = started.Add(time.Duration(min(reply.Auth.TTL, 86400)-30) * time.Second)
	return a.value, nil
}

func (a *appRoleAuth) invalidateOnDenial(token string, err error) {
	if !errors.Is(err, errVaultForbidden) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.value == token {
		a.refreshAt = time.Time{}
		a.value = ""
	}
}
