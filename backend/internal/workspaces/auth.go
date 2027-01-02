package workspaces

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	transactionCookie = "__Host-dobox-login"
	sessionCookie     = "__Host-dobox-session"
	sessionLifetime   = 8 * time.Hour
)

type AuthConfig struct {
	Issuer       string
	Origin       string
	BackendURL   string
	ClientID     string
	ClientSecret string
	SessionKey   string
	Refresh      bool
}

type Auth struct {
	introspectionURL string
	introspectionMu  sync.Mutex
	introspected     map[[sha256.Size]byte]mcpIdentity
	instructionKey   [sha256.Size]byte
	issuer           string
	origin           string
	oauth            oauth2.Config
	verifier         *oidc.IDTokenVerifier
	cookies          cipher.AEAD
	client           *http.Client
	sessionMu        sync.Mutex
	sessions         map[string]*session
}

type session struct {
	mu      sync.Mutex
	token   accessToken
	refresh string
	expires time.Time
}

type identityTransport struct {
	issuerHost string
	backend    *url.URL
	transport  http.RoundTripper
}

func (t identityTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Host != t.issuerHost || request.URL.Scheme != "https" {
		return nil, errors.New("the OIDC server returned an unexpected endpoint")
	}
	request = request.Clone(request.Context())
	request.Host = t.issuerHost
	request.URL.Scheme = t.backend.Scheme
	request.URL.Host = t.backend.Host
	request.Header.Set("X-Forwarded-Proto", "https")
	return t.transport.RoundTrip(request)
}

type transaction struct {
	State, Nonce, Verifier, ReturnTo string
	Expires                          time.Time
}

type Account struct {
	SessionID string    `json:"sid,omitempty"`
	Subject   string    `json:"sub"`
	Name      string    `json:"name"`
	Expires   time.Time `json:"expires"`
}

// ValidOrigin accepts an HTTPS origin without a path. It goes into a response header.
func ValidOrigin(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Host != "" && value == "https://"+parsed.Host && !strings.ContainsAny(parsed.Host, ";,*'")
}

func NewAuth(ctx context.Context, cfg AuthConfig) (*Auth, error) {
	if !ValidOrigin(cfg.Origin) {
		return nil, errors.New("WORKSPACES_ORIGIN must be an HTTPS origin without a path")
	}
	issuerURL, err := url.Parse(cfg.Issuer)
	if err != nil || issuerURL.Scheme != "https" || issuerURL.Host == "" || cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("configure an HTTPS OIDC issuer and confidential client")
	}
	key, err := base64.StdEncoding.DecodeString(cfg.SessionKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("WORKSPACES_SESSION_KEY must be 32 random bytes, base64 encoded")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	cookies, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if cfg.BackendURL != "" {
		backend, err := url.Parse(cfg.BackendURL)
		if err != nil || (backend.Scheme != "http" && backend.Scheme != "https") || !strings.HasSuffix(backend.Hostname(), ".svc.cluster.local") || backend.User != nil || backend.Path != "" || backend.RawQuery != "" || backend.Fragment != "" {
			return nil, errors.New("WORKSPACES_OIDC_BACKEND must be a Kubernetes service origin")
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		client.Transport = identityTransport{issuerHost: issuerURL.Host, backend: backend, transport: transport}
	}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, client), cfg.Issuer)
	if err != nil {
		return nil, errors.New("BasaltPass discovery failed")
	}
	var metadata struct {
		Introspection string `json:"introspection_endpoint"`
	}
	if err := provider.Claims(&metadata); err != nil {
		return nil, errors.New("Invalid BasaltPass discovery metadata.")
	}
	if metadata.Introspection != "" {
		endpoint, err := url.Parse(metadata.Introspection)
		if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil || endpoint.Fragment != "" {
			return nil, errors.New("BasaltPass introspection must use an HTTPS endpoint.")
		}
	}
	scopes := []string{oidc.ScopeOpenID, "profile", "email"}
	if cfg.Refresh {
		scopes = append(scopes, oidc.ScopeOfflineAccess)
	}
	return &Auth{
		introspectionURL: metadata.Introspection, instructionKey: sha256.Sum256(append([]byte("dobox-task-instructions"), key...)), issuer: cfg.Issuer, origin: cfg.Origin, cookies: cookies, client: client,
		verifier: provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}),
		oauth: oauth2.Config{
			ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Endpoint: provider.Endpoint(),
			RedirectURL: cfg.Origin + "/auth/callback", Scopes: scopes,
		},
	}, nil
}

func (a *Auth) save(w http.ResponseWriter, name string, value any, expires time.Time) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	nonce := make([]byte, a.cookies.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	sealed := a.cookies.Seal(nonce, nonce, data, []byte(name))
	a.setCookie(w, name, base64.RawURLEncoding.EncodeToString(sealed), expires, 0)
	return nil
}

func (a *Auth) read(r *http.Request, name string, value any) error {
	cookie, err := r.Cookie(name)
	if err != nil {
		return err
	}
	data, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	length := a.cookies.NonceSize()
	if err != nil || len(data) < length {
		return errors.New("invalid cookie")
	}
	plain, err := a.cookies.Open(nil, data[:length], data[length:], []byte(name))
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, value)
}

func (a *Auth) setCookie(w http.ResponseWriter, name, value string, expires time.Time, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", Expires: expires, MaxAge: maxAge,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

func returnPath(path string) string {
	if id, ok := strings.CutPrefix(path, "/workspaces/"); ok && projectID.MatchString(id) {
		return path
	}
	return "/"
}

func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	txn := transaction{
		State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(),
		ReturnTo: returnPath(r.URL.Query().Get("return")), Expires: time.Now().Add(8 * time.Minute),
	}
	if err := a.save(w, transactionCookie, txn, txn.Expires); err != nil {
		http.Error(w, "Unable to start sign-in.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, a.oauth.AuthCodeURL(txn.State, oauth2.S256ChallengeOption(txn.Verifier), oidc.Nonce(txn.Nonce)), http.StatusFound)
}

func (a *Auth) Callback(w http.ResponseWriter, r *http.Request) {
	var txn transaction
	readErr := a.read(r, transactionCookie, &txn)
	a.setCookie(w, transactionCookie, "", time.Time{}, -1)
	if readErr != nil || time.Now().After(txn.Expires) || subtle.ConstantTimeCompare([]byte(txn.State), []byte(r.URL.Query().Get("state"))) != 1 || r.URL.Query().Get("code") == "" {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	ctx = oidc.ClientContext(ctx, a.client)
	token, err := a.oauth.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(txn.Verifier))
	if err != nil {
		http.Redirect(w, r, "/?login=exchange", http.StatusSeeOther)
		return
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := a.verifier.Verify(ctx, raw)
	if err != nil || id.Subject == "" || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(txn.Nonce)) != 1 {
		http.Redirect(w, r, "/?login=identity", http.StatusSeeOther)
		return
	}
	claims := struct {
		Name     string `json:"name"`
		Username string `json:"preferred_username"`
		Email    string `json:"email"`
	}{}
	if err := id.Claims(&claims); err != nil {
		http.Redirect(w, r, "/?login=identity", http.StatusSeeOther)
		return
	}
	name := claims.Name
	if name == "" {
		name = claims.Username
	}
	if name == "" {
		name = claims.Email
	}
	if name == "" {
		name = "BasaltPass account"
	}
	if runes := []rune(name); len(runes) > 96 {
		name = string(runes[:96])
	}
	account := Account{SessionID: rand.Text(), Subject: id.Subject, Name: name, Expires: time.Now().Add(sessionLifetime)}
	if err := a.save(w, sessionCookie, account, account.Expires); err != nil {
		http.Error(w, "Unable to save sign-in.", http.StatusInternalServerError)
		return
	}
	saved := &session{token: boundedToken(token), refresh: token.RefreshToken, expires: account.Expires}
	if saved.refresh == "" {
		saved.expires = saved.token.expires
	}
	a.sessionMu.Lock()
	a.pruneSessions()
	if a.sessions == nil {
		a.sessions = make(map[string]*session)
	}
	a.sessions[account.SessionID] = saved
	a.sessionMu.Unlock()
	http.Redirect(w, r, returnPath(txn.ReturnTo), http.StatusSeeOther)
}

func (a *Auth) Account(r *http.Request) (Account, bool) {
	var account Account
	err := a.read(r, sessionCookie, &account)
	return account, err == nil && account.Subject != "" && time.Now().Before(account.Expires)
}

func (a *Auth) owner(account Account) string {
	sum := sha256.Sum256([]byte(a.issuer + "\x00" + account.Subject))
	return hex.EncodeToString(sum[:24])
}

func (a *Auth) Logout(w http.ResponseWriter, account Account) {
	a.sessionMu.Lock()
	delete(a.sessions, account.SessionID)
	a.pruneSessions()
	a.sessionMu.Unlock()
	a.setCookie(w, sessionCookie, "", time.Time{}, -1)
	w.WriteHeader(http.StatusNoContent)
}

func (a *Auth) pruneSessions() {
	for id, saved := range a.sessions {
		if time.Now().After(saved.expires) {
			delete(a.sessions, id)
		}
	}
}

func boundedToken(token *oauth2.Token) accessToken {
	expires := token.Expiry
	if ceiling := time.Now().Add(time.Hour); expires.IsZero() || expires.After(ceiling) {
		expires = ceiling
	}
	return accessToken{value: token.AccessToken, expires: expires}
}

// sessionToken renews the access token when less than need of its lifetime is left.
func (a *Auth) sessionToken(ctx context.Context, id string, need time.Duration) accessToken {
	a.sessionMu.Lock()
	a.pruneSessions()
	saved := a.sessions[id]
	a.sessionMu.Unlock()
	if saved == nil {
		return accessToken{}
	}
	// Refresh tokens are single use: a second concurrent use revokes the sign-in.
	saved.mu.Lock()
	defer saved.mu.Unlock()
	if saved.refresh != "" && saved.token.expires.Before(time.Now().Add(need)) {
		// Finish even if the caller leaves, or the replacement token is lost.
		renew, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
		token, err := a.oauth.TokenSource(oidc.ClientContext(renew, a.client), &oauth2.Token{RefreshToken: saved.refresh}).Token()
		cancel()
		var rejected *oauth2.RetrieveError
		if err == nil {
			saved.token, saved.refresh = boundedToken(token), token.RefreshToken
		} else if errors.As(err, &rejected) && rejected.Response != nil && rejected.Response.StatusCode < 500 && rejected.Response.StatusCode != http.StatusTooManyRequests {
			saved.refresh = ""
		}
	}
	if time.Now().After(saved.token.expires) {
		return accessToken{}
	}
	return saved.token
}
