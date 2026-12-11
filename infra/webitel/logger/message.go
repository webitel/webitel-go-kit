package logger

import (
	"time"
)

// RequiredFields are the fields every Message carries.
type RequiredFields struct {
	UserID      int    `json:"userId"` //nolint:tagliatelle // wire format read by the logger service
	UserIP      string `json:"userIp"` //nolint:tagliatelle // wire format read by the logger service
	Date        int64  `json:"date"`
	Action      string `json:"action"`
	OperationID string `json:"operationId"` //nolint:tagliatelle // wire format read by the logger service
}

// Record is one changed object.
type Record struct {
	ID       string `json:"id,omitempty"`
	NewState any    `json:"newState,omitempty"` //nolint:tagliatelle // wire format read by the logger service
}

// Message is the body published to Exchange.
type Message struct {
	RequiredFields `json:"requiredFields"` //nolint:tagliatelle // wire format read by the logger service

	Records []*Record `json:"records,omitempty"`
}

// NewMessage returns a Message of action by the user userID, dated now.
func NewMessage(userID int64, userIP string, action Action, recordID string, recordBody any) *Message {
	return &Message{
		RequiredFields: RequiredFields{
			UserID: int(userID),
			UserIP: userIP,
			Date:   time.Now().Unix(),
			Action: action.String(),
		},
		Records: []*Record{{
			ID:       recordID,
			NewState: recordBody,
		}},
	}
}

// NewCreateMessage returns a Message of the creation of the record recordID.
func NewCreateMessage(userID int64, userIP, recordID string, recordBody any) *Message {
	return NewMessage(userID, userIP, CreateAction, recordID, recordBody)
}

// NewUpdateMessage returns a Message of the change of the record recordID.
func NewUpdateMessage(userID int64, userIP, recordID string, recordBody any) *Message {
	return NewMessage(userID, userIP, UpdateAction, recordID, recordBody)
}

// NewDeleteMessage returns a Message of the removal of the record recordID.
func NewDeleteMessage(userID int64, userIP, recordID string) *Message {
	return NewMessage(userID, userIP, DeleteAction, recordID, nil)
}
