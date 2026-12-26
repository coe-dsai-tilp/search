package search

import (
	"encoding/json"
	"net/http"
)

// Problem is an error the caller is told about, in the form of api.md.
type Problem struct {
	Type   string
	Status int
	Title  string
	Detail string
	Extra  map[string]any
}

func (p *Problem) Error() string { return p.Type + ": " + p.Detail }

func malformed(detail string) *Problem {
	return &Problem{Type: "malformed-request", Status: 400, Title: "The request could not be read", Detail: detail}
}

func invalid(pointer, message string) *Problem {
	return &Problem{Type: "validation", Status: 422, Title: "The request failed validation", Detail: message,
		Extra: map[string]any{"errors": []map[string]string{{"pointer": pointer, "message": message}}}}
}

func unauthenticated() *Problem {
	return &Problem{Type: "unauthenticated", Status: 401, Title: "Authentication is required",
		Detail: "The token is invalid or expired."}
}

func suspended() *Problem {
	return &Problem{Type: "user-suspended", Status: 403, Title: "The account is suspended"}
}

func coreUnavailable() *Problem {
	return &Problem{Type: "core-unavailable", Status: 503, Title: "Search is not available",
		Detail: "What you may see could not be checked. Try again in a moment."}
}

func (s *Server) writeProblem(w http.ResponseWriter, r *http.Request, p *Problem) {
	body := map[string]any{"type": s.cfg.ProblemBase + p.Type, "title": p.Title, "status": p.Status,
		"instance": r.URL.Path, "request_id": requestID(r.Context())}
	if p.Detail != "" {
		body["detail"] = p.Detail
	}
	for k, v := range p.Extra {
		body[k] = v
	}
	if p.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	}
	if p.Status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "5")
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(body)
}
