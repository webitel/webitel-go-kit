package fts_test

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/webitel/webitel-go-kit/infra/webitel/fts"
)

func ExampleClient_Create() {
	var pub fts.Publisher // rabbitmq.Publisher of infra/pubsub/rabbitmq

	c, err := fts.New(pub)
	if err != nil {
		panic(err)
	}

	err = c.Create(context.Background(), 1, "cases", int64(42), map[string]string{"subject": "VPN is down"})
	if err != nil {
		panic(err)
	}
}

func ExampleNewMessageJSON() {
	body, err := fts.NewMessageJSON(1, "cases", int64(42), map[string]string{"subject": "VPN is down"})
	if err != nil {
		panic(err)
	}

	fmt.Println(string(body))
	// Output: {"id":"42","domain_id":1,"object_name":"cases","body":{"subject":"VPN is down"}}
}

// A numeric id is read as its decimal string, without exponent.
func ExampleMessageID_UnmarshalJSON() {
	var m fts.Message
	if err := json.Unmarshal([]byte(`{"id":1234567890}`), &m); err != nil {
		panic(err)
	}

	fmt.Println(m.ID)
	// Output: 1234567890
}
