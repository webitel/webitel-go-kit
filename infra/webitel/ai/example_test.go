package ai_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"google.golang.org/grpc/metadata"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"
	generalpb "buf.build/gen/go/webitel/general/protocolbuffers/go"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"

	"github.com/webitel/webitel-go-kit/infra/webitel/ai"
)

func ExampleClient_GenerateText() {
	var d discovery.Discovery // for example, from discoveryfx.Module

	client, err := ai.Dial(d, grpcclient.Config{})
	if err != nil {
		fmt.Println(err)

		return
	}
	defer client.Close()

	ctx := metadata.AppendToOutgoingContext(context.Background(), "x-webitel-access", "token")

	resp, err := client.GenerateText(ctx, &aipb.GenerateTextRequest{Generation: &aipb.TextGeneration{
		Profile:      &generalpb.UUIDLookup{Id: "0198c0de-0000-7000-8000-000000000000"},
		UsageContext: &aipb.UsageContext{Source: "my_service.summary"},
		Input:        "Hello",
	}})
	if err != nil {
		fmt.Println(err)

		return
	}

	fmt.Println(resp.GetResult().GetText())
}

func ExampleClient_GenerateWithTools() {
	type city struct {
		Name string `json:"name" jsonschema:"Name of the city, for example Lviv"`
		Unit string `json:"unit,omitempty" jsonschema:"Unit of the temperature"`
		Days int    `json:"days,omitempty" jsonschema:"Days of the forecast"`
	}

	type weather struct {
		Degrees float64 `json:"degrees"`
	}

	tools, err := ai.NewTools(
		ai.NewTool("get_weather", "Current weather in a city.",
			func(ctx context.Context, in city) (weather, error) {
				return weather{Degrees: 21}, nil // ask the weather service about in.Name
			},
			ai.WithEnum("unit", "celsius", "fahrenheit"),
			ai.WithRange("days", 1, 7)),
	)
	if err != nil {
		fmt.Println(err)

		return
	}

	var client *ai.Client // from ai.Dial

	answer, err := client.GenerateWithTools(context.Background(), &aipb.GenerateTextRequest{
		Generation: &aipb.TextGeneration{
			Profile:      &generalpb.UUIDLookup{Id: "0198c0de-0000-7000-8000-000000000000"},
			UsageContext: &aipb.UsageContext{Source: "my_service.assistant"},
			Input:        "What is the weather in Lviv?",
		},
	}, tools)
	if err != nil {
		fmt.Println(err)

		return
	}

	fmt.Println(answer.GetText())
}

func ExampleClient_OpenVoice() {
	var (
		client *ai.Client // from ai.Dial
		tools  *ai.Tools  // from ai.NewTools
	)

	// Ask twice whether the customer is still there, then say goodbye and hang up.
	timers, err := ai.NewTimers(ai.NewTimer("silence", 10*time.Second,
		func(_ context.Context, fired ai.FiredTimer) (ai.TimerReply, error) {
			if fired.Count > 2 {
				return ai.TimerReply{Say: "Say goodbye.", Finish: true}, nil
			}

			return ai.TimerReply{Say: "Ask whether the customer is still there."}, nil
		}))
	if err != nil {
		fmt.Println(err)

		return
	}

	session, err := client.OpenVoice(context.Background(), &aipb.VoiceSetup{
		Profile:          &generalpb.UUIDLookup{Id: "0198c0de-0000-7000-8000-000000000000"},
		UsageContext:     &aipb.UsageContext{Source: "my_service.voice"},
		StartMessage:     "Greet the customer.",
		ReturnTranscript: true,
	}, ai.Handlers{Tools: tools, Timers: timers})
	if err != nil {
		fmt.Println(err)

		return
	}
	defer session.Close()

	// Now FreeSWITCH connects the call to session.Connection() with session.DialogID().

	for {
		event, err := session.Next()
		if errors.Is(err, io.EOF) {
			return // the conversation is over
		}

		if err != nil {
			fmt.Println(err)

			return
		}

		switch {
		case event.Transcript != nil:
			fmt.Println(event.Transcript.GetSpeaker(), event.Transcript.GetText())
		case event.Timer != nil:
			fmt.Println("silence number", event.Timer.Count)
		}
	}
}
