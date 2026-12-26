package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/safety"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// TargetCheck says whether the address a run is about to load answers at all.
type TargetCheck struct {
	// OK is true for any HTTP answer. A 404 at "/" is normal for an API.
	OK        bool    `json:"ok"`
	Status    int     `json:"status,omitempty"`
	LatencyMs float64 `json:"latencyMs,omitempty"`
	// URL is the address that was asked, after adding a missing "http://".
	URL string `json:"url"`
	// Local is true for this machine and private networks. For anything else the
	// user is asked whether real customers use it.
	Local bool `json:"local"`
	// Problem is why no answer came, for the screen to explain in the user's
	// language; Detail is the raw error.
	Problem verdict.Problem `json:"problem,omitempty"`
	Detail  string          `json:"detail,omitempty"`
	// Suggest is an address that probably works instead.
	Suggest string `json:"suggest,omitempty"`
}

const targetCheckLimit = 5 * time.Second

// checkTarget answers POST /target/check {baseUrl, path?, skipTlsVerify?} with one
// harmless GET, so a wrong port shows up while the address is typed and not after a
// failed run.
func (s *Server) checkTarget(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	var in struct {
		BaseURL       string `json:"baseUrl"`
		Path          string `json:"path"`
		SkipTLSVerify bool   `json:"skipTlsVerify"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("decode: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, CheckTarget(r.Context(), in.BaseURL, in.Path, in.SkipTLSVerify))
}

// CheckTarget sends one GET to baseURL (plus path) and reports what came back.
func CheckTarget(ctx context.Context, baseURL, path string, skipTLSVerify bool) TargetCheck {
	u, err := domain.ParseTarget(baseURL)
	if err != nil {
		return TargetCheck{URL: baseURL, Problem: verdict.ProblemInvalid, Detail: err.Error()}
	}
	out := TargetCheck{URL: u.String(), Local: safety.Private(ctx, u.Hostname())}

	ctx, cancel := context.WithTimeout(ctx, targetCheckLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(u.String(), "/")+"/"+strings.TrimLeft(path, "/"), nil)
	if err != nil {
		out.Problem, out.Detail = verdict.ProblemInvalid, err.Error()
		return out
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: skipTLSVerify}
	began := time.Now()
	resp, err := (&http.Client{
		Transport: tr,
		// The first answer is the one that counts; following a redirect could leave
		// the address the user gave.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}).Do(req)
	if err != nil {
		out.Problem, out.Detail = targetProblem(err), err.Error()
		if out.Problem == verdict.ProblemRefused && inContainer() && isLoopbackHost(u.Hostname()) {
			// Inside a container, localhost is the container.
			u.Host = net.JoinHostPort("host.docker.internal", portOf(u))
			out.Suggest = u.String()
		}
		return out
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	out.OK, out.Status = true, resp.StatusCode
	out.LatencyMs = float64(time.Since(began).Microseconds()) / 1000
	return out
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func inContainer() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

func targetProblem(err error) verdict.Problem {
	var (
		dns     *net.DNSError
		slow    net.Error
		unknown x509.UnknownAuthorityError
		name    x509.HostnameError
		invalid x509.CertificateInvalidError
		record  tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.EHOSTDOWN), errors.Is(err, syscall.ENETUNREACH):
		return verdict.ProblemRefused
	case errors.As(err, &dns):
		return verdict.ProblemNotFound
	case errors.As(err, &unknown), errors.As(err, &name), errors.As(err, &invalid), errors.As(err, &record),
		strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"): // net/http has no type for it
		return verdict.ProblemTLS
	case errors.As(err, &slow) && slow.Timeout():
		return verdict.ProblemTimeout
	default:
		return verdict.ProblemOther
	}
}
