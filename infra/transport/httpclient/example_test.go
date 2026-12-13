package httpclient_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	"github.com/webitel/webitel-go-kit/infra/transport/httpclient"
)

func ExampleNew() {
	client, err := httpclient.New(httpclient.Config{},
		httpclient.WithEgressPolicy(egress.Policy{Ports: []uint16{443}}),
	)
	if err != nil {
		log.Fatal(err)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		"https://hooks.example/notify", strings.NewReader(`{"event":"created"}`))
	if err != nil {
		log.Fatal(err)
	}

	resp, err := client.Do(req)
	if errors.Is(err, egress.ErrDenied) {
		log.Print("webhook target is not allowed")
		return
	}
	if err != nil {
		log.Fatal(err)
	}
	_ = resp.Body.Close()
}

func ExampleNew_internalTargets() {
	client, err := httpclient.New(httpclient.Config{
		TLS: httpclient.TLS{CA: "/certs/ca.pem", Cert: "/certs/tls.crt", Key: "/certs/tls.key"},
	}, httpclient.WithInternalTargets())
	if err != nil {
		log.Fatal(err)
	}

	resp, err := client.Get("https://storage.internal/healthz")
	if err != nil {
		log.Fatal(err)
	}
	_ = resp.Body.Close()
}

func ExampleClient() {
	client, err := httpclient.New(httpclient.Config{},
		httpclient.WithEgressPolicy(egress.Policy{Ports: []uint16{443}}),
	)
	if err != nil {
		log.Fatal(err)
	}

	_, err = client.Get("http://user:pass@hooks.example:8080/notify?token=secret")
	fmt.Println(err)
	// Output: Get "http://REDACTED:REDACTED@hooks.example:8080/notify?token=REDACTED": egress: address not allowed: port 8080
}

func ExampleWithProxy() {
	proxy := httpclient.FromEnvironment()
	proxy.File = "/etc/webitel/proxy.yaml" // http_proxy, https_proxy, no_proxy; reread every minute

	client, err := httpclient.New(httpclient.Config{},
		httpclient.WithEgressPolicy(egress.Policy{Ports: []uint16{443}}),
		httpclient.WithProxy(proxy),
	)
	if err != nil {
		log.Fatal(err)
	}

	resp, err := client.Get("https://hooks.example/notify")
	if err != nil {
		log.Fatal(err)
	}
	_ = resp.Body.Close()
}
