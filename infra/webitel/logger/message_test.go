package logger

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMessageJSON(t *testing.T) {
	update := newTestMessage()
	update.OperationID = "op"

	del, err := NewDeleteMessage(10, "10.0.0.1", "7")
	require.NoError(t, err)
	del.Date = 1

	tests := []struct {
		name string
		msg  *Message
		want string
	}{
		{
			name: "update",
			msg:  update,
			want: `{"records":[{"id":"7","newState":{"name":"x"}}],"requiredFields":{"userId":10,"userIp":"10.0.0.1","date":1733400000,"action":"update","operationId":"op"}}`,
		},
		{
			name: "delete",
			msg:  del,
			want: `{"records":[{"id":"7"}],"requiredFields":{"userId":10,"userIp":"10.0.0.1","date":1,"action":"delete","operationId":""}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(tt.msg)

			require.NoError(t, err)
			assert.JSONEq(t, tt.want, string(body))
		})
	}
}
