package discovery

// Endpoint returns a service URL, such as "grpc://10.0.0.1:8080", once the service listens.
type Endpoint func() (string, error)
