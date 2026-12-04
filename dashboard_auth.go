package main

import (
	"crypto/rand"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookie   = "khajaane_session"
	challengeCookie = "khajaane_oidc"
	sessionTTL      = 8 * time.Hour
	challengeTTL    = 5 * time.Minute
	maxAuthEntries  = 512
)

type dashboardAuthConfig struct {
	Origin                string
	AdminUsername         string
	AdminPasswordHashFile string
	OIDC                  *dashboardOIDCConfig
}

type dashboardAuth struct {
	origin        *url.URL
	username      string
	passwordHash  []byte
	oidc          *dashboardOIDC
	mu            sync.Mutex
	sessions      map[string]time.Time
	challenges    map[string]oidcChallenge
	attempts      map[string]loginAttempts
	passwordSlots chan struct{}
}

type loginAttempts struct {
	count int
	until time.Time
}

func newDashboardAuth(cfg *dashboardAuthConfig) (*dashboardAuth, error) {
	if cfg == nil {
		return nil, errors.New("DashboardAuth is required when DashboardAddress is set")
	}
	origin, err := url.Parse(cfg.Origin)
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.Path != "" ||
		origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || origin.Opaque != "" {
		return nil, errors.New("DashboardAuth Origin must be a bare HTTP origin")
	}
	hostIP := net.ParseIP(origin.Hostname())
	loopback := strings.EqualFold(origin.Hostname(), "localhost") || hostIP != nil && hostIP.IsLoopback()
	if origin.Scheme != "https" && !(origin.Scheme == "http" && loopback) {
		return nil, errors.New("DashboardAuth Origin requires HTTPS outside loopback")
	}
	if !identifier.MatchString(cfg.AdminUsername) || !filepath.IsAbs(cfg.AdminPasswordHashFile) {
		return nil, errors.New("configure a local admin username and absolute password hash file")
	}
	hash, err := readCredentialFile(cfg.AdminPasswordHashFile)
	if err != nil {
		return nil, errors.New("could not read dashboard admin password hash file")
	}
	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil || cost < 12 || cost > 14 {
		return nil, errors.New("dashboard requires a bcrypt hash with cost 12 to 14")
	}
	a := &dashboardAuth{
		origin: origin, username: cfg.AdminUsername, passwordHash: []byte(hash),
		sessions: make(map[string]time.Time), challenges: make(map[string]oidcChallenge),
		attempts: make(map[string]loginAttempts), passwordSlots: make(chan struct{}, 2),
	}
	if cfg.OIDC != nil {
		a.oidc, err = newDashboardOIDC(cfg.OIDC, origin.String()+"/auth/oidc/callback")
		if err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (a *dashboardAuth) cookie(w http.ResponseWriter, name, value string, ttl time.Duration) {
	maxAge := int(ttl.Seconds())
	if maxAge == 0 {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: a.cookieName(name), Value: value, Path: "/", MaxAge: maxAge,
		Secure: a.origin.Scheme == "https", HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

func (a *dashboardAuth) cookieName(name string) string {
	if a.origin.Scheme == "https" {
		return "__Host-" + name
	}
	return name
}

func (a *dashboardAuth) cookieValue(r *http.Request, name string) string {
	cookie, err := r.Cookie(a.cookieName(name))
	if err != nil || len(cookie.Value) > 128 {
		return ""
	}
	return cookie.Value
}

func (a *dashboardAuth) signedIn(r *http.Request) bool {
	token := a.cookieValue(r, sessionCookie)
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Now().Before(a.sessions[token])
}

func (a *dashboardAuth) startSession(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	token := rand.Text()
	previous := a.cookieValue(r, sessionCookie)
	a.mu.Lock()
	delete(a.sessions, previous)
	for id, expires := range a.sessions {
		if !expires.After(now) {
			delete(a.sessions, id)
		}
	}
	if len(a.sessions) >= maxAuthEntries {
		a.mu.Unlock()
		http.Error(w, "Too many active sessions", http.StatusServiceUnavailable)
		return
	}
	a.sessions[token] = now.Add(sessionTTL)
	a.mu.Unlock()
	a.cookie(w, sessionCookie, token, sessionTTL)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *dashboardAuth) require(next http.Handler, api bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.signedIn(r) {
			if api {
				http.Error(w, "Authentication required", http.StatusUnauthorized)
			} else {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *dashboardAuth) sameOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != a.origin.String() {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

var loginTemplate = template.Must(template.ParseFS(dashboardFiles, "web/login.html"))

func (a *dashboardAuth) loginPage(w http.ResponseWriter, r *http.Request) {
	if a.signedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	a.renderLogin(w, http.StatusOK, "")
}

func (a *dashboardAuth) renderLogin(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = loginTemplate.ExecuteTemplate(w, "login.html", struct {
		SSO     bool
		Message string
	}{a.oidc != nil, message})
}

func (a *dashboardAuth) localLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid sign-in request", http.StatusBadRequest)
		return
	}
	if !a.allowAttempt("local", r) {
		a.renderLogin(w, http.StatusTooManyRequests, "Too many attempts. Try again in a minute.")
		return
	}
	select {
	case a.passwordSlots <- struct{}{}:
		defer func() { <-a.passwordSlots }()
	default:
		http.Error(w, "Sign-in busy", http.StatusServiceUnavailable)
		return
	}
	password := r.PostForm.Get("password")
	if len(password) > 72 {
		password = ""
	}
	err := bcrypt.CompareHashAndPassword(a.passwordHash, []byte(password))
	if err != nil || r.PostForm.Get("username") != a.username {
		a.renderLogin(w, http.StatusUnauthorized, "Invalid username or password.")
		return
	}
	a.startSession(w, r)
}

func (a *dashboardAuth) allowAttempt(method string, r *http.Request) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	peer = method + "/" + peer
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for ip, attempt := range a.attempts {
		if !attempt.until.After(now) {
			delete(a.attempts, ip)
		}
	}
	attempt := a.attempts[peer]
	if attempt.count >= 8 || (attempt.count == 0 && len(a.attempts) >= maxAuthEntries) {
		return false
	}
	if attempt.count == 0 {
		attempt.until = now.Add(time.Minute)
	}
	attempt.count++
	a.attempts[peer] = attempt
	return true
}

func (a *dashboardAuth) logout(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	delete(a.sessions, a.cookieValue(r, sessionCookie))
	a.mu.Unlock()
	a.cookie(w, sessionCookie, "", 0)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
