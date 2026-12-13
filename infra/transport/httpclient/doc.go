// Package httpclient builds an [http.Client] that dials through the egress
// policy: [WithEgressPolicy] for tenant targets, [WithInternalTargets] for
// addresses from code and configuration. Errors of Client.Do hold the full
// URL; pass them through [RedactError] before logging.
//
// A client is built from the deployment [Config] and code [Option] values.
// The destinations must be chosen explicitly: [WithEgressPolicy] for targets
// that come from tenants, [WithInternalTargets] for addresses from code and
// configuration:
//
//	client, err := httpclient.New(cfg,
//		httpclient.WithEgressPolicy(egress.Policy{}),
//		httpclient.WithUserAgent("flow/26.02.0"),
//	)
//	if err != nil {
//		return err
//	}
//
// Replacing Client.Transport removes the checks of the package.
package httpclient
