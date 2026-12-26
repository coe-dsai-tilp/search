package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Core asks the API about the caller, always with the caller's own token.
type Core struct {
	base    string
	timeout time.Duration
	client  *http.Client
}

// NewCore makes the client. A redirect is not followed, so the caller's token never
// goes anywhere but Core.
func NewCore(cfg Config) *Core {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = 32
	t.Proxy = nil
	return &Core{base: cfg.CoreURL + "/api/v1", timeout: cfg.CoreTimeout, client: &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// errNotFound means that Core says there is no such Run, or that the caller may not
// see it. Core does not say which.
var errNotFound = errors.New("not found in Core")

// unavailable is any other reason that Core gave no usable answer.
type unavailable struct{ why string }

func (e unavailable) Error() string { return "core: " + e.why }

const maxCoreBody = 8 << 20

func (c *Core) get(ctx context.Context, path, token string, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	if id := requestID(ctx); id != "" {
		req.Header.Set("X-Request-Id", id)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return unavailable{err.Error()}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxCoreBody+1))
	if err != nil || len(body) > maxCoreBody {
		return unavailable{"the answer was cut off or too long"}
	}
	if res.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, dst); err != nil {
			return unavailable{"the answer is not the JSON expected"}
		}
		return nil
	}

	var p struct {
		Type  string `json:"type"`
		Title string `json:"title"`
	}
	_ = json.Unmarshal(body, &p)
	kind := p.Type[strings.LastIndex(p.Type, "/")+1:]
	switch {
	case res.StatusCode == http.StatusNotFound && kind == "not-found":
		return errNotFound
	case res.StatusCode == http.StatusUnauthorized && token != "":
		return unauthenticated()
	case kind == "user-suspended":
		return suspended()
	case kind == "onboarding-required" || kind == "email-not-allowed" || kind == "user-erased":
		return &Problem{Type: kind, Status: res.StatusCode, Title: p.Title}
	}
	return unavailable{fmt.Sprintf("status %d %s", res.StatusCode, kind)}
}

// Grant is one permission of the caller, in the form that the search database takes.
type Grant struct {
	Permission string  `json:"permission"`
	ScopeType  string  `json:"scope_type"`
	ScopeID    *string `json:"scope_id"`
}

// The permissions that decide who finds what (pgdb, docs/search/data-model.md).
const permissionNames = "content.read_enrolled,content.read,preview.read,run.write,run.approve,run.takedown"

// Permissions asks what the caller may do, on every search. The answer is not kept.
func (c *Core) Permissions(ctx context.Context, token string) ([]Grant, error) {
	var out struct {
		Items *[]struct {
			Permission string `json:"permission"`
			Scope      struct {
				Type string  `json:"type"`
				ID   *string `json:"id"`
			} `json:"scope"`
		} `json:"items"`
		Suspended bool `json:"suspended"`
	}
	err := c.get(ctx, "/users/me/permissions?names="+url.QueryEscape(permissionNames), token, &out)
	if errors.Is(err, errNotFound) {
		return nil, unavailable{"it has no permissions call"}
	}
	if err != nil {
		return nil, err
	}
	if out.Suspended {
		return nil, suspended()
	}
	if out.Items == nil {
		return nil, unavailable{"the permissions are missing"}
	}
	grants := make([]Grant, 0, len(*out.Items))
	for _, it := range *out.Items {
		// A grant with no scope id counts everywhere, so only the platform may lack one.
		if it.Scope.ID == nil && it.Scope.Type != "platform" {
			return nil, unavailable{"a permission has no scope id"}
		}
		grants = append(grants, Grant{it.Permission, it.Scope.Type, it.Scope.ID})
	}
	return grants, nil
}

// Run is what the service needs of a Run. The two references go out as Core gave them.
type Run struct {
	ID         string          `json:"id"`
	Short      string          `json:"short"`
	Name       string          `json:"name"`
	Course     json.RawMessage `json:"course"`
	CurrentRev *int            `json:"current_rev"`
}

// Item is one lesson of the outline, with whether the caller may read it now.
type Item struct {
	ItemID string          `json:"item_id"`
	Title  string          `json:"title"`
	Kind   string          `json:"kind"`
	Read   json.RawMessage `json:"read"`
}

// Run reads a Run as the caller, by id or short form.
func (c *Core) Run(ctx context.Context, token, ref string) (*Run, error) {
	var r Run
	if err := c.get(ctx, "/runs/"+url.PathEscape(ref), token, &r); err != nil {
		return nil, err
	}
	if r.ID == "" {
		return nil, unavailable{"the run has no id"}
	}
	return &r, nil
}

// Readable returns the lessons of a Run that the caller may read now, by item id.
func (c *Core) Readable(ctx context.Context, token, runID string) (map[string]Item, error) {
	var out struct {
		Items []Item `json:"items"`
	}
	if err := c.get(ctx, "/runs/"+url.PathEscape(runID)+"/items", token, &out); err != nil {
		return nil, err
	}
	readable := make(map[string]Item, len(out.Items))
	for _, it := range out.Items {
		var read struct {
			Allowed bool `json:"allowed"`
		}
		if json.Unmarshal(it.Read, &read) == nil && read.Allowed {
			readable[it.ItemID] = it
		}
	}
	return readable, nil
}
