package logger_test

import (
	"context"
	"fmt"

	"github.com/webitel/webitel-go-kit/infra/webitel/logger"
)

func ExampleClient_ForObject() {
	var pub logger.Publisher // rabbitmq.Publisher of infra/pubsub/rabbitmq

	c, err := logger.New(pub)
	if err != nil {
		panic(err)
	}

	cases, err := c.ForObject("cases")
	if err != nil {
		panic(err)
	}

	msg := logger.NewUpdateMessage(10, "10.0.0.1", "42", map[string]string{"subject": "VPN is down"})

	operationID, err := cases.Send(context.Background(), 1, msg)
	if err != nil {
		panic(err)
	}

	_ = operationID
}

func ExampleValidateMessage() {
	msg := logger.NewCreateMessage(0, "", "42", map[string]string{"subject": "VPN is down"})

	fmt.Println(logger.ValidateMessage(msg))
	// Output:
	// logger: invalid message: user ip required
	// user id required
}
