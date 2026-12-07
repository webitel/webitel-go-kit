package fts

import (
	"encoding/json"
	"fmt"
)

// Routing keys of the messages published to Exchange.
const (
	MessageCreate = "create"
	MessageUpdate = "update"
	MessageDelete = "delete"
)

type MessageID string

type Message struct {
	ID         MessageID       `json:"id"`
	DomainID   int64           `json:"domain_id,omitempty"`
	ObjectName string          `json:"object_name,omitempty"`
	Date       int64           `json:"date,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

func (id *MessageID) UnmarshalJSON(data []byte) error {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("fts: cannot unmarshal MessageID: %w", err)
	}

	if f, ok := raw.(float64); ok {
		raw = int64(f)
	}

	*id = MessageID(fmt.Sprintf("%v", raw))

	return nil
}

func NewMessageID(v any) MessageID {
	return MessageID(fmt.Sprintf("%v", v))
}

func NewMessageJSON(domainID int64, objectName string, id, row any) ([]byte, error) {
	m := Message{
		ID:         NewMessageID(id),
		DomainID:   domainID,
		ObjectName: objectName,
	}

	if row != nil {
		body, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}

		m.Body = body
	}

	return json.Marshal(m)
}
