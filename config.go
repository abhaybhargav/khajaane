package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const maxPayload = 1 << 20

type config struct {
	Socket            string
	SocketGroup       *int
	State             string
	DisableAudit      bool
	Roles             map[string]roleConfig
	AllowInsecureDemo bool
	VaultAddress      string
	VaultAppRole      *appRoleConfig
	DashboardAddress  string
	DashboardHost     string
	VaultNamespace    string
	AllowLoopbackHTTP bool
	Operations        map[string]operation
}

type roleConfig struct {
	VaultAppRole *appRoleConfig
	Socket       string
	SocketGroup  *int
	Operations   []string
}

type operation struct {
	Postgres       *postgresOperation
	Method         string
	URL            string
	VaultPath      string
	VaultField     string
	AuthHeader     string
	AuthPrefix     string
	ResponseFields []string
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
var vaultPath = regexp.MustCompile(`^[A-Za-z0-9_-]+/data/[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*$`)

func loadConfig(path string) (config, error) {
	var c config
	file, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer file.Close()
	raw, err := readBounded(file, maxPayload)
	if err != nil {
		return c, fmt.Errorf("read configuration: %w", err)
	}
	if err := decode(bytes.NewReader(raw), &c, true); err != nil {
		return c, errors.New("invalid configuration JSON")
	}
	if (!c.DisableAudit && !filepath.IsAbs(c.State)) ||
		(!validEndpoint(c.VaultAddress, c.AllowLoopbackHTTP, true) &&
			!(c.AllowInsecureDemo && validDemoVault(c.VaultAddress))) ||
		len(c.Operations) == 0 {
		return c, errors.New("invalid state, Vault, or operations configuration")
	}
	for id, op := range c.Operations {
		if !identifier.MatchString(id) {
			return c, fmt.Errorf("invalid operation name %q", id)
		}
		if op.Postgres != nil {
			if op.URL != "" || op.Method != "" || op.VaultField != "" || op.AuthHeader != "" ||
				op.AuthPrefix != "" || len(op.ResponseFields) != 0 || !dynamicPath.MatchString(op.VaultPath) ||
				op.Postgres.validate(c.AllowInsecureDemo) != nil {
				return c, fmt.Errorf("invalid PostgreSQL operation %q", id)
			}
			continue
		}
		switch op.Method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return c, fmt.Errorf("invalid method for operation %q", id)
		}
		switch strings.ToLower(op.AuthHeader) {
		case "authorization", "x-api-key", "api-key":
			op.AuthHeader = http.CanonicalHeaderKey(op.AuthHeader)
		default:
			return c, fmt.Errorf("invalid authentication header for operation %q", id)
		}
		if !validEndpoint(op.URL, c.AllowLoopbackHTTP, false) ||
			!vaultPath.MatchString(op.VaultPath) || op.VaultField == "" || !safeHeader(op.AuthPrefix) {
			return c, fmt.Errorf("invalid configuration for operation %q", id)
		}
		c.Operations[id] = op
	}
	if len(c.Roles) == 0 {
		names := make([]string, 0, len(c.Operations))
		for name := range c.Operations {
			names = append(names, name)
		}
		c.Roles = map[string]roleConfig{"default": {Socket: c.Socket, SocketGroup: c.SocketGroup, Operations: names}}
	} else if c.Socket != "" || c.SocketGroup != nil {
		return c, errors.New("configure Roles or the legacy Socket, not both")
	}
	sockets := make(map[string]bool, len(c.Roles))
	files := make(map[string]bool)
	for name, role := range c.Roles {
		if role.VaultAppRole == nil && len(c.Roles) == 1 {
			role.VaultAppRole = c.VaultAppRole
		}
		if !role.VaultAppRole.valid(c.State) {
			return c, fmt.Errorf("invalid Vault AppRole for role %q", name)
		}
		for _, path := range []string{role.VaultAppRole.RoleIDFile, role.VaultAppRole.SecretIDFile} {
			path = filepath.Clean(path)
			if files[path] {
				return c, errors.New("AppRole ID files must be distinct across broker roles")
			}
			files[path] = true
		}
		c.Roles[name] = role
	}
	if c.DashboardAddress != "" {
		if c.AllowInsecureDemo && os.Getenv("DASHBOARD_HOST") != "" {
			c.DashboardHost = os.Getenv("DASHBOARD_HOST")
		}
		if c.DashboardHost != "" && !dashboardHostname.MatchString(c.DashboardHost) {
			return c, errors.New("dashboard host must be a hostname without a port")
		}
		host, port, err := net.SplitHostPort(c.DashboardAddress)
		ip := net.ParseIP(host)
		if err != nil || port == "" || (!c.AllowInsecureDemo && (ip == nil || !ip.IsLoopback())) {
			return c, errors.New("dashboard requires a numeric loopback listener outside demo mode")
		}
	}
	for name, role := range c.Roles {
		socket := filepath.Clean(role.Socket)
		if !identifier.MatchString(name) || !filepath.IsAbs(role.Socket) || sockets[socket] ||
			socket == filepath.Clean(c.State) || files[socket] ||
			(role.SocketGroup != nil && *role.SocketGroup < 0) {
			return c, fmt.Errorf("invalid socket configuration for role %q", name)
		}
		sockets[socket] = true
		for _, op := range role.Operations {
			if _, ok := c.Operations[op]; !ok {
				return c, fmt.Errorf("unknown operation %q in role %q", op, name)
			}
		}
	}
	return c, nil
}

func validDemoVault(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" {
		return false
	}
	u.Scheme = "https"
	return validEndpoint(u.String(), false, true)
}

func validEndpoint(raw string, allowLoopback, vault bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if vault && (strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.ForceQuery) {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return allowLoopback && u.Scheme == "http" && ip != nil && ip.IsLoopback()
}

func safeHeader(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 32 || value[i] > 126 {
			return false
		}
	}
	return true
}

func decode(reader io.Reader, target any, strict bool) error {
	d := json.NewDecoder(reader)
	d.UseNumber()
	if strict {
		d.DisallowUnknownFields()
	}
	if err := d.Decode(target); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func externalClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:  (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns: 64, MaxIdleConnsPerHost: 16, MaxConnsPerHost: 32,
			IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 5 * time.Second,
			ForceAttemptHTTP2: true,
		},
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
