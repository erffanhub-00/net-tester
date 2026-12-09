package engine

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/erffanhub-00/net-tester/internal/config"
)

// maxHTTPBodyBytes caps how much of a response body is drained.
// The status is already known; draining more only burns bandwidth
// and CPU on a hostile or broken server.
const maxHTTPBodyBytes = 64 * 1024

// httpSamples is one measurement pass over a target.
type httpSamples struct {
	samples      []float64
	distribution map[int]int
	connectTimes []float64
	ttfbTimes    []float64
	tlsTimes     []float64
	timeouts     int
	certErrors   int
	requestErr   string
}

// drainHTTPBody discards at most maxHTTPBodyBytes and closes body.
func drainHTTPBody(body io.ReadCloser) int64 {
	n, _ := io.Copy(io.Discard, io.LimitReader(body, maxHTTPBodyBytes))
	body.Close()
	return n
}

// isCertError reports whether err is a TLS certificate
// verification failure (as opposed to a network failure).
func isCertError(err error) bool {
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return true
	}
	return strings.Contains(err.Error(), "certificate")
}

// httpTest performs N HTTP(S) requests and measures per-request
// timings with httptrace: DNS (measured once, separately), connect
// time, TLS handshake time, time to first byte and total time.
// Redirects are followed (net/http default, up to 10).
//
// A response that arrives counts as a sample even when its status
// is an error code (404, 500, ...): the server answered, so the
// network path works. Only transport errors and timeouts count as
// loss.
//
// HTTPS is measured with certificate verification ON, on the same
// connections that produce the samples (no separate probe, so no
// probe/measure gap). Only when verification fails and no verified
// sample arrived does it re-measure with verification off, and
// that fallback is labelled: TLSValid=false, a Note, a
// "(TLS invalid)" display status, and the score penalty. When no
// response arrives at all, TLSValid stays nil (unknown) and the
// Note says so — unknown is never reported as valid.
func httpTest(ctx context.Context, t config.Target, o Options) *Result {
	r := &Result{Target: t, Sent: o.Packets, HTTPDistribution: map[int]int{}}

	scheme := "http"
	if t.Method == config.MethodHTTPS {
		scheme = "https"
	}
	targetURL := scheme + "://" + net.JoinHostPort(t.Host, itoa(t.Port))

	// Resolve once first, with timing.
	ip, dnsMs, err := resolveHost(ctx, t.Host, o.HTTPTimeout)
	if err != nil {
		r.Status = StatusDNSError
		r.Error = err.Error()
		return r
	}
	r.ResolvedIP = ip
	r.DNSMs = dnsMs

	// measure runs the sample loop. insecure=false is the normal,
	// verified measurement; insecure=true is only the labelled
	// fallback after certificate verification has already failed.
	measure := func(insecure bool) httpSamples {
		out := httpSamples{distribution: map[int]int{}}
		// dialMs holds the TCP connect time of the current request,
		// measured in DialContext below.
		var dialMs float64
		transport := &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				RootCAs:    o.TLSRootCAs,
				// Only ever true for the labelled fallback above.
				InsecureSkipVerify: insecure, //nolint:gosec // labelled TLS-invalid fallback
			},
			// Measure the TCP connect in the dialer itself: httptrace
			// ConnectStart/ConnectDone do not fire on every platform
			// (Windows CI measured connect=0 for localhost), while the
			// dial always runs, so this is the reliable measurement.
			DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
				start := time.Now()
				conn, err := (&net.Dialer{Timeout: o.HTTPTimeout}).DialContext(dialCtx, network, addr)
				dialMs = time.Since(start).Seconds() * 1000
				return conn, err
			},
			Proxy: proxyFor(o),
		}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: o.HTTPTimeout}

		for i := 0; i < o.Packets; i++ {
			if ctx.Err() != nil {
				break
			}
			var firstByte, tlsStart time.Time
			var tlsMs float64
			dialMs = 0
			trace := &httptrace.ClientTrace{
				GotFirstResponseByte: func() { firstByte = time.Now() },
				TLSHandshakeStart:    func() { tlsStart = time.Now() },
				TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
					if err == nil && !tlsStart.IsZero() {
						tlsMs = time.Since(tlsStart).Seconds() * 1000
					}
				},
			}
			reqCtx := httptrace.WithClientTrace(ctx, trace)
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
			if err != nil {
				out.requestErr = err.Error()
				continue
			}
			start := time.Now()
			resp, err := client.Do(req)
			total := time.Since(start).Seconds() * 1000
			if err != nil {
				if isTimeout(err) {
					out.timeouts++
				}
				if isCertError(err) {
					out.certErrors++
				}
				continue
			}
			drainHTTPBody(resp.Body)
			ttfbMs := firstByte.Sub(start).Seconds() * 1000
			if ttfbMs <= 0 {
				// First byte was already in when Do returned (or the
				// trace hook did not fire); time-to-headers is the
				// honest fallback.
				ttfbMs = total
			}
			out.distribution[resp.StatusCode]++
			out.samples = append(out.samples, total)
			out.connectTimes = append(out.connectTimes, dialMs)
			out.ttfbTimes = append(out.ttfbTimes, ttfbMs)
			if tlsMs > 0 {
				out.tlsTimes = append(out.tlsTimes, tlsMs)
			}
		}
		return out
	}

	measured := measure(false)
	if t.Method == config.MethodHTTPS {
		switch {
		case measured.certErrors > 0 && len(measured.samples) == 0:
			valid := false
			r.TLSValid = &valid
			r.Note = "TLS invalid — measured without certificate verification"
			measured = measure(true)
		case measured.certErrors > 0:
			valid := false
			r.TLSValid = &valid
			r.Note = "TLS invalid — some requests failed certificate verification"
		case len(measured.samples) > 0:
			valid := true
			r.TLSValid = &valid
		default:
			// No verified response: validity is unknown, not good.
			r.Note = "TLS validity unknown — no verified response"
		}
	}
	r.Samples = measured.samples
	r.HTTPDistribution = measured.distribution
	if measured.requestErr != "" && len(measured.samples) == 0 {
		r.Error = measured.requestErr
	}
	timeouts := measured.timeouts
	connectTimes, ttfbTimes := measured.connectTimes, measured.ttfbTimes
	r.TLSHandshakeMs = avgOf(measured.tlsTimes)

	r.Received = len(r.Samples)
	if r.Sent > 0 {
		r.LossPct = float64(r.Sent-r.Received) / float64(r.Sent) * 100
	}
	stats := Summarise(r.Samples)
	r.Avg, r.Min, r.Max = stats.Avg, stats.Min, stats.Max
	r.Jitter, r.StdDev = stats.Jitter, stats.StdDev
	r.P50, r.P95, r.P99 = stats.P50, stats.P95, stats.P99
	r.ConnectMs = avgOf(connectTimes)
	r.TTFBMs = avgOf(ttfbTimes)
	r.TotalMs = r.Avg
	r.HTTPStatus = dominantStatus(r.HTTPDistribution)

	switch {
	case r.Received == 0 && timeouts == r.Sent:
		r.Status = StatusTimeout
		r.Error = "request timed out"
	case r.Received == 0:
		r.Status = StatusUnreachable
		r.Error = "no response"
	default:
		r.Status = LossStatus(r.LossPct)
	}
	return r
}

func avgOf(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

// proxyFor returns the proxy function for the transport: the -proxy
// flag wins; otherwise the proxy environment variables are
// honoured. An invalid flag URL disables the proxy rather than
// failing the run.
func proxyFor(o Options) func(*http.Request) (*url.URL, error) {
	if strings.TrimSpace(o.Proxy) != "" {
		if pu, err := url.Parse(strings.TrimSpace(o.Proxy)); err == nil {
			return http.ProxyURL(pu)
		}
		return nil
	}
	return proxyFromEnv
}

// proxyFromEnv resolves the proxy from the environment for req,
// with the same scheme rules as http.ProxyFromEnvironment: an
// https URL uses HTTPS_PROXY, an http URL uses HTTP_PROXY, and
// ALL_PROXY is the fallback for either. NO_PROXY bypasses the
// proxy, and loopback is always direct.
//
// It reads the environment on every call. The standard library's
// ProxyFromEnvironment caches the configuration once per process,
// so it would miss environment changes and cannot be tested with
// t.Setenv; this keeps the same observable behaviour without the
// cache.
func proxyFromEnv(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	host := req.URL.Hostname()
	if host == "" || isLoopbackHost(host) || noProxyMatch(host) {
		return nil, nil
	}
	var raw string
	switch req.URL.Scheme {
	case "https":
		raw = firstProxyEnv("HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy")
	default:
		raw = firstProxyEnv("HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy")
	}
	if raw == "" {
		return nil, nil
	}
	return url.Parse(raw)
}

func firstProxyEnv(names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
	}
	return ""
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// noProxyMatch reports whether host is listed in NO_PROXY
// (comma-separated, exact or suffix match, "*" matches all).
func noProxyMatch(host string) bool {
	raw := firstProxyEnv("NO_PROXY", "no_proxy")
	if raw == "" {
		return false
	}
	host = strings.ToLower(strings.TrimSpace(host))
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		// An entry may carry a port; compare hosts only.
		if h, _, err := net.SplitHostPort(entry); err == nil {
			entry = h
		}
		if host == entry || strings.HasSuffix(host, "."+entry) {
			return true
		}
	}
	return false
}

// dominantStatus returns the most common status code.
func dominantStatus(dist map[int]int) int {
	best, bestCount := 0, 0
	for code, n := range dist {
		if n > bestCount {
			best, bestCount = code, n
		}
	}
	return best
}
