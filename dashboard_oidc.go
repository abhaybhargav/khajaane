package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type dashboardOIDCConfig struct {
	Issuer           string
	ClientID         string
	ClientSecretFile string
	AllowedSubjects  []string
}

type dashboardOIDC struct {
	issuer   string
	oauth    oauth2.Config
	allowed  map[string]bool
	mu       sync.Mutex
	provider *oidc.Provider
	client   *http.Client
}

type oidcChallenge struct {
	verifier string
	nonce    string
	expires  time.Time
}

func newDashboardOIDC(cfg *dashboardOIDCConfig, redirect string) (*dashboardOIDC, error) {
	issuer, err := url.Parse(cfg.Issuer)
	if err != nil || !validEndpoint(cfg.Issuer, false, false) || issuer.RawQuery != "" ||
		issuer.ForceQuery || cfg.ClientID == "" ||
		!filepath.IsAbs(cfg.ClientSecretFile) || len(cfg.AllowedSubjects) == 0 {
		return nil, errors.New("configure OIDC HTTPS issuer, client, and allowed subjects")
	}
	secret, err := readCredentialFile(cfg.ClientSecretFile)
	if err != nil {
		return nil, errors.New("could not read OIDC client secret file")
	}
	allowed := make(map[string]bool, len(cfg.AllowedSubjects))
	for _, id := range cfg.AllowedSubjects {
		if id == "" {
			return nil, errors.New("OIDC subjects must be nonempty")
		}
		allowed[id] = true
	}
	return &dashboardOIDC{
		issuer: cfg.Issuer, allowed: allowed, client: externalClient(),
		oauth: oauth2.Config{ClientID: cfg.ClientID, ClientSecret: secret, RedirectURL: redirect, Scopes: []string{oidc.ScopeOpenID}},
	}, nil
}

func (o *dashboardOIDC) configuration(ctx context.Context) (oauth2.Config, *oidc.IDTokenVerifier, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider == nil {
		provider, err := oidc.NewProvider(oidc.ClientContext(ctx, o.client), o.issuer)
		if err != nil {
			return oauth2.Config{}, nil, err
		}
		endpoint := provider.Endpoint()
		if !validEndpoint(endpoint.AuthURL, false, false) || !validEndpoint(endpoint.TokenURL, false, false) {
			return oauth2.Config{}, nil, errors.New("OIDC endpoints require HTTPS")
		}
		var discovery struct {
			JWKSURI string `json:"jwks_uri"`
		}
		if err := provider.Claims(&discovery); err != nil || !validEndpoint(discovery.JWKSURI, false, false) {
			return oauth2.Config{}, nil, errors.New("OIDC JWKS endpoint requires HTTPS")
		}
		o.oauth.Endpoint = endpoint
		o.provider = provider
	}
	return o.oauth, o.provider.Verifier(&oidc.Config{ClientID: o.oauth.ClientID}), nil
}

func (a *dashboardAuth) oidcStart(w http.ResponseWriter, r *http.Request) {
	if !a.allowAttempt("oidc", r) {
		a.renderLogin(w, http.StatusTooManyRequests, "Too many attempts. Try again in a minute.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	config, _, err := a.oidc.configuration(ctx)
	if err != nil {
		a.renderLogin(w, http.StatusServiceUnavailable, "SSO is temporarily unavailable.")
		return
	}
	state := rand.Text()
	challenge := oidcChallenge{verifier: oauth2.GenerateVerifier(), nonce: rand.Text(), expires: time.Now().Add(challengeTTL)}
	previous := a.cookieValue(r, challengeCookie)
	a.mu.Lock()
	delete(a.challenges, previous)
	for id, ch := range a.challenges {
		if !ch.expires.After(time.Now()) {
			delete(a.challenges, id)
		}
	}
	if len(a.challenges) >= maxAuthEntries {
		a.mu.Unlock()
		http.Error(w, "Too many sign-in attempts", http.StatusServiceUnavailable)
		return
	}
	a.challenges[state] = challenge
	a.mu.Unlock()
	a.cookie(w, challengeCookie, state, challengeTTL)
	http.Redirect(w, r, config.AuthCodeURL(state, oauth2.S256ChallengeOption(challenge.verifier), oidc.Nonce(challenge.nonce)), http.StatusSeeOther)
}

func (a *dashboardAuth) oidcCallback(w http.ResponseWriter, r *http.Request) {
	state := a.cookieValue(r, challengeCookie)
	query := r.URL.Query()
	if state == "" || subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
		a.renderLogin(w, http.StatusUnauthorized, "SSO sign-in could not be verified.")
		return
	}
	a.mu.Lock()
	challenge := a.challenges[state]
	delete(a.challenges, state)
	a.mu.Unlock()
	a.cookie(w, challengeCookie, "", 0)
	if !challenge.expires.After(time.Now()) || query.Get("code") == "" || query.Has("error") {
		a.renderLogin(w, http.StatusUnauthorized, "SSO sign-in could not be verified.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	ctx = oidc.ClientContext(ctx, a.oidc.client)
	config, verifier, err := a.oidc.configuration(ctx)
	if err != nil {
		a.renderLogin(w, http.StatusServiceUnavailable, "SSO is temporarily unavailable.")
		return
	}
	token, err := config.Exchange(ctx, query.Get("code"), oauth2.VerifierOption(challenge.verifier))
	if err != nil {
		a.renderLogin(w, http.StatusUnauthorized, "SSO sign-in could not be verified.")
		return
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := verifier.Verify(ctx, raw)
	if err != nil || id.Nonce != challenge.nonce ||
		(id.AccessTokenHash != "" && id.VerifyAccessToken(token.AccessToken) != nil) {
		a.renderLogin(w, http.StatusUnauthorized, "SSO sign-in could not be verified.")
		return
	}
	if !a.oidc.allowed[id.Subject] {
		a.renderLogin(w, http.StatusForbidden, "This SSO account is not authorized.")
		return
	}
	a.startSession(w, r)
}
