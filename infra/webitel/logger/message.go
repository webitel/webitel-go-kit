package logger

import (
	"time"
)

type RequiredFields struct {
	UserID      int    `json:"userId"` //nolint:tagliatelle // wire format read by the logger service
	UserIP      string `json:"userIp"` //nolint:tagliatelle // wire format read by the logger service
	Date        int64  `json:"date"`
	Action      string `json:"action"`
	OperationID string `json:"operationId"` //nolint:tagliatelle // wire format read by the logger service
}

type Record struct {
	ID       string `json:"id,omitempty"`
	NewState any    `json:"newState,omitempty"` //nolint:tagliatelle // wire format read by the logger service
}

type Message struct {
	RequiredFields `json:"requiredFields"` //nolint:tagliatelle // wire format read by the logger service

	Records []*Record `json:"records,omitempty"`
}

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

func NewCreateMessage(userID int64, userIP, recordID string, recordBody any) *Message {
	return NewMessage(userID, userIP, CreateAction, recordID, recordBody)
}

func NewUpdateMessage(userID int64, userIP, recordID string, recordBody any) *Message {
	return NewMessage(userID, userIP, UpdateAction, recordID, recordBody)
}

func NewDeleteMessage(userID int64, userIP, recordID string) *Message {
	return NewMessage(userID, userIP, DeleteAction, recordID, nil)
}
