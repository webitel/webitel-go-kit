package ratelimit

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"google.golang.org/grpc/codes"
)

// // HttpAddress [Value]
// func HttpRemoteIP(req *http.Request) (ip netip.Addr, ok bool) {
// 	if req == nil || req.RemoteAddr == "" {
// 		// err = fmt.Errorf("!http.Request.RemoteAddr")
// 		return // netip.Addr{}, false
// 	}
// 	peer, err := netip.ParseAddrPort(req.RemoteAddr)
// 	if ok = (err == nil); ok {
// 		return peer.Addr(), true
// 	}
// 	ip, re := netip.ParseAddr(req.RemoteAddr)
// 	if ok = (re == nil); ok {
// 		return ip, true
// 	}
// 	// invalid: addr:port
// 	return // netip.Addr{}, false
// }

// HTTP middlware
func HttpMiddleware(front Handler, back http.Handler) http.Handler {

	if back == nil {
		// DEFAULT
		back = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// (200) OK
			w.WriteHeader(http.StatusOK)
		})
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		ctx := r.Context()
		req := NewRequest(
			ctx, func(req *Request) {
				req.Http = r
			},
		)

		status, err := front.LimitRequest(&req)

		if err != nil {
			HttpWriteError(w, err)
			return // terminate
		}

		if !HttpWriteStatus(w, status) {
			// Forbidden | Denied
			return // terminate
		}

		// +passthrough
		// [ OK ] invoke ..
		back.ServeHTTP(w, r)
	})
}

func HttpWriteStatus(w http.ResponseWriter, res *Status) (ok bool) {

	if res == nil {
		// Not affected !
		return true
	}

	if res.Limit == 0 {
		// No [Limit] applied !
		// Check permitted ?
		if res.Allowed > 0 {
			// +[ALLOWED]
			return true
		}
		// -[DENIED] for ALL !
		HttpWriteError(w, ErrForbidden)
		return false // terminate !
	}

	head := w.Header()
	headQuota := func(name string, value int64) {
		if value == 0 {
			return // undefined
		}
		head.Set(name, strconv.FormatInt(int64(value), 10))
	}
	headQuota(H1LimitQuota, int64(res.Limit))
	// headQuota("X-RateLimit-Allowed", 1) // ~ res.Allowed
	headQuota(H1LimitRemaining, int64(res.Remaining))
	headQuota(H1LimitResetAfter, MinSeconds(res.ResetAfter))

	if !res.OK() {
		// RateLimit quota exceeded !
		headQuota(H1RetryAfter, MinSeconds(res.RetryAfter))
		HttpWriteError(w, ErrFloodWait)
		return false // terminate
	}

	// +passthrough
	return true
}

// httpError is the JSON body of an error response.
type httpError struct {
	Code    int    `json:"code"`
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
}

// HttpWriteError writes err as a JSON error response.
func HttpWriteError(w http.ResponseWriter, err error) {
	const mediatype = "application/json; charset=utf-8"

	var body httpError
	switch errors.Code(err) {
	case codes.ResourceExhausted:
		body = httpError{Code: http.StatusTooManyRequests, Status: errors.ID(err), Message: err.Error()}
	case codes.PermissionDenied:
		body = httpError{Code: http.StatusForbidden, Status: errors.ID(err), Message: err.Error()}
	default:
		body = httpError{Code: http.StatusInternalServerError, Message: http.StatusText(http.StatusInternalServerError)}
	}

	// Marshaling a struct of an integer and strings cannot fail.
	data, _ := json.MarshalIndent(body, "", "  ")

	w.Header().Set("Content-Type", mediatype)
	w.WriteHeader(body.Code)

	_, _ = w.Write(data)
}
