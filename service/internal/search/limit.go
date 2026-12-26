package search

import (
	"crypto/rand"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

func newRequestID() string { return rand.Text() }

// clientIP is the address of the caller. Behind a proxy it comes from the header the
// proxy sets, for example CF-Connecting-IP. With no header set, a caller cannot
// choose their own address.
func clientIP(r *http.Request, header string) string {
	if header != "" {
		ip := strings.TrimSpace(strings.Split(r.Header.Get(header), ",")[0])
		if net.ParseIP(ip) != nil {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// limiter counts the searches of each address, in windows of a minute.
type limiter struct {
	perMinute int
	mu        sync.Mutex
	windows   map[string]window
	swept     time.Time
}

type window struct {
	start time.Time
	count int
}

func newLimiter(perMinute int) *limiter {
	return &limiter{perMinute: perMinute, windows: map[string]window{}}
}

// over counts one search. Over the limit, it returns the seconds to wait.
func (l *limiter) over(key string, now time.Time) string {
	if l.perMinute == 0 {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.windows[key]
	if now.Sub(w.start) >= time.Minute {
		w = window{start: now}
	}
	w.count++
	l.windows[key] = w
	if len(l.windows) > 10000 && now.Sub(l.swept) >= time.Minute {
		l.swept = now
		for k, v := range l.windows {
			if now.Sub(v.start) >= time.Minute {
				delete(l.windows, k)
			}
		}
	}
	if w.count <= l.perMinute {
		return ""
	}
	return strconv.Itoa(int(w.start.Add(time.Minute).Sub(now).Seconds()) + 1)
}
