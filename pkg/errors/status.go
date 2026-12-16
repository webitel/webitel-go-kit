package errors

import (
	"cmp"
	"encoding/json"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// statusClientClosedRequest is non-standard (nginx), so http.StatusText has no text for it.
const statusClientClosedRequest = 499

type gatewayError struct {
	ID     string `json:"id"`
	Detail string `json:"detail"`
	Code   int32  `json:"code"`
	Status string `json:"status"`
}

func (e gatewayError) isGateway() bool {
	return (e.ID != "" || e.Detail != "") && (e.Code != 0 || e.Status != "")
}

// Status puts id and detail in the message as the API Gateway JSON body.
// The detail reaches the client as is, so it must not carry internal error text.
func Status(code codes.Code, id, detail string) *status.Status {
	httpCode := HTTPStatusFromCode(code)

	text := http.StatusText(httpCode)
	if httpCode == statusClientClosedRequest {
		text = "Client Closed Request"
	}

	body, _ := json.Marshal(gatewayError{
		ID:     id,
		Detail: detail,
		Code:   int32(httpCode),
		Status: text,
	})

	return status.New(code, string(body))
}

// FromStatus reads the ID and the detail back from a message built by [Status].
func FromStatus(st *status.Status) error {
	if st == nil || st.Code() == codes.OK {
		return nil
	}

	msg := st.Message()
	wrappers := []Wrapper{WithCode(st.Code())}

	var body gatewayError
	if err := json.Unmarshal([]byte(msg), &body); err == nil && body.isGateway() {
		msg = cmp.Or(body.Detail, body.ID)
		if body.ID != "" {
			wrappers = append(wrappers, WithID(body.ID))
		}
	}

	return New(msg, append(wrappers, WithCause(st.Err()))...)
}

// HTTPStatusFromCode maps codes the same way grpc-gateway does.
func HTTPStatusFromCode(code codes.Code) int {
	switch code {
	case codes.OK:
		return http.StatusOK
	case codes.Canceled:
		return statusClientClosedRequest
	case codes.Unknown:
		return http.StatusInternalServerError
	case codes.InvalidArgument:
		return http.StatusBadRequest
	case codes.DeadlineExceeded:
		return http.StatusGatewayTimeout
	case codes.NotFound:
		return http.StatusNotFound
	case codes.AlreadyExists:
		return http.StatusConflict
	case codes.PermissionDenied:
		return http.StatusForbidden
	case codes.Unauthenticated:
		return http.StatusUnauthorized
	case codes.ResourceExhausted:
		return http.StatusTooManyRequests
	case codes.FailedPrecondition:
		return http.StatusBadRequest
	case codes.Aborted:
		return http.StatusConflict
	case codes.OutOfRange:
		return http.StatusBadRequest
	case codes.Unimplemented:
		return http.StatusNotImplemented
	case codes.Internal:
		return http.StatusInternalServerError
	case codes.Unavailable:
		return http.StatusServiceUnavailable
	case codes.DataLoss:
		return http.StatusInternalServerError
	default:
		return http.StatusInternalServerError
	}
}
