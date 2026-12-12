package acp

import (
	"errors"
	"fmt"
)

// JSON-RPC error codes. The first five are JSON-RPC 2.0's own; the last two
// are the ones the ACP spec adds for agents.
const (
	ErrCodeParseError       = -32700
	ErrCodeInvalidRequest   = -32600
	ErrCodeMethodNotFound   = -32601
	ErrCodeInvalidParams    = -32602
	ErrCodeInternalError    = -32603
	ErrCodeAuthRequired     = -32000
	ErrCodeResourceNotFound = -32002
)

// RequestError is a handler error that knows the JSON-RPC code its request
// must be answered with. Any other error is an internal error (-32603).
type RequestError struct {
	Code    int
	Message string
	Data    interface{}
}

func (e *RequestError) Error() string { return e.Message }

// invalidParams is the error for malformed parameters and unsupported values
// (-32602): an unknown mode id, an unknown config option, a bad session id.
func invalidParams(format string, args ...interface{}) error {
	return &RequestError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

func notInitialized() error {
	return &RequestError{Code: ErrCodeInvalidRequest, Message: "not initialized: send initialize first"}
}

// unknownSession is the error for a request that names a session that is not
// active on the connection. The ACP spec asks for -32002 with data.sessionId.
func unknownSession(sessionID string) error {
	return &RequestError{
		Code:    ErrCodeResourceNotFound,
		Message: fmt.Sprintf("session not found: %s", sessionID),
		Data:    map[string]string{"sessionId": sessionID},
	}
}

// requestErrorCode is the code (and data) a failed handler must be answered
// with.
func requestErrorCode(err error) (int, interface{}) {
	var re *RequestError
	if errors.As(err, &re) {
		return re.Code, re.Data
	}
	return ErrCodeInternalError, nil
}
