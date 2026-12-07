package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type staticToken string

func (t staticToken) Token(context.Context) (string, error) { return string(t), nil }

func TestGetNeverFollowsARedirect(t *testing.T) {
	var leaked bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization") != ""
	}))
	defer elsewhere.Close()
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/api/v1/me", http.StatusTemporaryRedirect)
	}))
	defer host.Close()

	c := &Client{Host: host.URL, HTTP: DefaultHTTP, Tokens: staticToken("secret")}
	var me User
	if err := c.Get(context.Background(), "/api/v1/me", &me); err == nil {
		t.Error("want an error for the redirect")
	}
	if leaked {
		t.Error("the token followed the redirect")
	}
}
