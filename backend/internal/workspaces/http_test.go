package workspaces

import (
	"crypto/aes"
	"crypto/cipher"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWorkspaceMutationsRequireSessionAndOrigin(t *testing.T) {
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	key, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	auth := &Auth{origin: "https://workspaces.test", issuer: "https://auth.test", cookies: key}
	server := Handler(auth, nil, t.TempDir())
	unauthenticated := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	reply := httptest.NewRecorder()
	server.ServeHTTP(reply, unauthenticated)
	if reply.Code != http.StatusUnauthorized {
		t.Fatalf("expected authentication, got %d", reply.Code)
	}
	expires := time.Now().Add(time.Minute)
	login := httptest.NewRecorder()
	if err := auth.save(login, sessionCookie, Account{Subject: "test-user", Expires: expires}, expires); err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, path, upgrade string }{
		{method: "POST", path: "/api/workspaces"},
		{method: "GET", path: "/api/workspaces/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/terminal", upgrade: "websocket"},
	} {
		request := httptest.NewRequest(route.method, route.path, nil)
		request.AddCookie(login.Result().Cookies()[0])
		request.Header.Set("Origin", "https://another.test")
		request.Header.Set("Upgrade", route.upgrade)
		reply := httptest.NewRecorder()
		server.ServeHTTP(reply, request)
		if reply.Code != http.StatusForbidden {
			t.Errorf("foreign origin %s returned %d", route.path, reply.Code)
		}
	}
}
