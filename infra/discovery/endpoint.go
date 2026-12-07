package discovery

// Endpoint returns a URL of the service once it listens, such as
// "grpc://10.0.0.1:8080".
type Endpoint func() (string, error)
