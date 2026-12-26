package embed

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func server(t *testing.T, status int, body string) *Client {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return New(s.URL + "/")
}

func TestTexts(t *testing.T) {
	good := `{"embeddings": [[3,4` + strings.Repeat(",0", Dim-2) + `]]}`
	v, err := server(t, 200, good).Texts(t.Context(), []string{"a"})
	if err != nil || v[0][0] != 0.6 || v[0][1] != 0.8 {
		t.Fatalf("not length 1: %v", err)
	}
	if s := Literal(v[0][:3]); s != "[0.6,0.8,0]" {
		t.Error(s)
	}
	for name, c := range map[string]*Client{
		"too few numbers": server(t, 200, `{"embeddings": [[1,2]]}`),
		"no vector":       server(t, 200, `{"embeddings": []}`),
		"all zeros":       server(t, 200, `{"embeddings": [[0`+strings.Repeat(",0", Dim-1)+`]]}`),
		"error":           server(t, 400, `{"error": "too long"}`),
	} {
		if _, err := c.Texts(t.Context(), []string{"a"}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestCheck(t *testing.T) {
	model := func(name, digest string) *Client {
		return server(t, 200, fmt.Sprintf(`{"models": [{"name": %q, "digest": %q}]}`, name, digest))
	}
	if err := model("bge-m3:latest", Version+"abc").Check(t.Context()); err != nil {
		t.Error(err)
	}
	if model("bge-m3:latest", "000000000000").Check(t.Context()) == nil {
		t.Error("another version was accepted")
	}
	if model("llama", Version).Check(t.Context()) == nil {
		t.Error("another model was accepted")
	}
}
