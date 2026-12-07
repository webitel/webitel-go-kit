package logger

import (
	"time"
)

// RequiredFields are the fields every Message carries.
type RequiredFields struct {
	UserID      int    `json:"userId"`
	UserIP      string `json:"userIp"`
	Date        int64  `json:"date"`
	Action      string `json:"action"`
	OperationID string `json:"operationId"`
}

// Record is one changed object.
type Record struct {
	ID       string `json:"id,omitempty"`
	NewState any    `json:"newState,omitempty"`
}

// Message is the body published to Exchange.
type Message struct {
	Records        []*Record `json:"records,omitempty"`
	RequiredFields `json:"requiredFields"`
}

// NewMessage returns a Message of action by the user userID, dated now.
func NewMessage(userID int64, userIP string, action Action, recordID string, recordBody any) (*Message, error) {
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
	}, nil
}

// NewCreateMessage returns a Message of the creation of the record recordID.
func NewCreateMessage(userID int64, userIP string, recordID string, recordBody any) (*Message, error) {
	return NewMessage(userID, userIP, CreateAction, recordID, recordBody)
}

// NewUpdateMessage returns a Message of the change of the record recordID.
func NewUpdateMessage(userID int64, userIP string, recordID string, recordBody any) (*Message, error) {
	return NewMessage(userID, userIP, UpdateAction, recordID, recordBody)
}

// NewDeleteMessage returns a Message of the removal of the record recordID.
func NewDeleteMessage(userID int64, userIP string, recordID string) (*Message, error) {
	return NewMessage(userID, userIP, DeleteAction, recordID, nil)
}
