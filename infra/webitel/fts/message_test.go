package fts

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMessageJSON(t *testing.T) {
	t.Run("marshal", func(t *testing.T) {
		got, err := json.Marshal(Message{
			ID:         "5",
			DomainID:   1,
			ObjectName: "cases",
			Date:       2,
			Body:       json.RawMessage(`{"a":1}`),
		})

		require.NoError(t, err)
		assert.JSONEq(t, `{"id":"5","domain_id":1,"object_name":"cases","date":2,"body":{"a":1}}`, string(got))
	})

	tests := []struct {
		name         string
		in           string
		wantID       MessageID
		wantDomainID int64
	}{
		{name: "numeric id", in: `{"id":5,"domain_id":1}`, wantID: "5", wantDomainID: 1},
		{name: "string id", in: `{"id":"a-1"}`, wantID: "a-1"},
	}

	for _, tt := range tests {
		t.Run("unmarshal "+tt.name, func(t *testing.T) {
			var m Message

			require.NoError(t, json.Unmarshal([]byte(tt.in), &m))

			assert.Equal(t, tt.wantID, m.ID)
			assert.Equal(t, tt.wantDomainID, m.DomainID)
		})
	}
}
