package grpcserver

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/selector"
	"google.golang.org/grpc"
	"google.golang.org/grpc/authz"
)

// AuthzPolicy says which peers may call which methods; a call that no Allow
// rule matches, or that a Deny rule matches, fails with PermissionDenied.
type AuthzPolicy struct {
	Name  string
	Allow []AuthzRule
	Deny  []AuthzRule
}

// AuthzRule matches a call by the peer's certificate and the method.
type AuthzRule struct {
	Name string
	// Principals identify the client certificate: each is matched against its
	// URI SANs if it has any, else its DNS SANs, else its subject. "x*" and
	// "*x" match by prefix and suffix, "*" matches any certificate, and ""
	// matches a call without one. None matches any peer.
	Principals []string
	// Methods are "/pkg.Service/Method" or "/pkg.Service/*"; none matches any
	// method.
	Methods []string
}

// authzPolicyJSON is the gRPC Authorization Policy (gRFC A43) that
// authz.NewStatic accepts.
type authzPolicyJSON struct {
	Name  string          `json:"name"`
	Allow []authzRuleJSON `json:"allow_rules"`
	Deny  []authzRuleJSON `json:"deny_rules,omitempty"`
}

type authzRuleJSON struct {
	Name    string            `json:"name"`
	Source  *authzSourceJSON  `json:"source,omitempty"`
	Request *authzRequestJSON `json:"request,omitempty"`
}

type authzSourceJSON struct {
	Principals []string `json:"principals"`
}

type authzRequestJSON struct {
	Paths []string `json:"paths"`
}

// authzJSON returns p in the format of authz.NewStatic.
func authzJSON(p AuthzPolicy) ([]byte, error) {
	return json.Marshal(authzPolicyJSON{
		Name:  p.Name,
		Allow: authzRulesJSON(p.Allow),
		Deny:  authzRulesJSON(p.Deny),
	})
}

func authzRulesJSON(rules []AuthzRule) []authzRuleJSON {
	if len(rules) == 0 {
		return nil
	}

	out := make([]authzRuleJSON, 0, len(rules))
	for _, r := range rules {
		j := authzRuleJSON{Name: r.Name}
		if len(r.Principals) > 0 {
			j.Source = &authzSourceJSON{Principals: r.Principals}
		}

		if len(r.Methods) > 0 {
			j.Request = &authzRequestJSON{Paths: r.Methods}
		}

		out = append(out, j)
	}

	return out
}

// newAuthz checks p against the TLS settings t and the service methods of
// [WithServiceMethods] and returns its interceptor.
func newAuthz(p AuthzPolicy, t TLS, serviceMethods []string) (*authz.StaticInterceptor, error) {
	if err := checkAuthzRules(p, t); err != nil {
		return nil, fmt.Errorf("grpcserver: WithAuthzPolicy: %w", err)
	}

	if err := checkServiceRules(p, serviceMethods); err != nil {
		return nil, fmt.Errorf("grpcserver: WithAuthzPolicy: %w", err)
	}

	policy, err := authzJSON(p)
	if err != nil {
		return nil, fmt.Errorf("grpcserver: WithAuthzPolicy: %w", err)
	}

	i, err := authz.NewStatic(string(policy))
	if err != nil {
		return nil, fmt.Errorf("grpcserver: WithAuthzPolicy: %w", err)
	}

	return i, nil
}

// checkAuthzRules returns an error for a rule that authz.NewStatic accepts
// but that would never match: a repeated name, which replaces the earlier
// rule, a method in another form, or Principals on a connection without
// client certificates.
func checkAuthzRules(p AuthzPolicy, t TLS) error {
	names := make(map[string]struct{}, len(p.Allow)+len(p.Deny))
	for _, r := range slices.Concat(p.Allow, p.Deny) {
		if r.Name != "" {
			if _, ok := names[r.Name]; ok {
				return fmt.Errorf("rule name %q is used twice", r.Name)
			}

			names[r.Name] = struct{}{}
		}

		for _, m := range r.Methods {
			if !isFullMethod(m) && !isServiceWildcard(m) {
				return fmt.Errorf("rule %q: method %q is not \"/pkg.Service/Method\" or \"/pkg.Service/*\"", r.Name, m)
			}
		}

		if len(r.Principals) > 0 && (!t.Enabled || t.ClientAuth == ClientCertNone) {
			return fmt.Errorf("rule %q has Principals, which need TLS with client certificates", r.Name)
		}
	}

	return nil
}

// checkServiceRules returns an error for an Allow rule that covers one of
// serviceMethods and does not name its callers: it has no Principals, or its
// Principals contain "" or "*". Auth skips service methods, so the rule is
// their only check.
func checkServiceRules(p AuthzPolicy, serviceMethods []string) error {
	for _, m := range serviceMethods {
		for _, r := range p.Allow {
			if !ruleCovers(r, m) {
				continue
			}

			switch {
			case len(r.Principals) == 0:
				return fmt.Errorf("rule %q must list the principals that may call service method %q", r.Name, m)
			case slices.Contains(r.Principals, ""):
				return fmt.Errorf("rule %q allows calls without a client certificate to service method %q", r.Name, m)
			case slices.Contains(r.Principals, "*"):
				return fmt.Errorf("rule %q allows any client certificate to call service method %q", r.Name, m)
			}
		}
	}

	return nil
}

// ruleCovers reports whether r matches the full method m by method: r has no
// Methods, lists m, or lists the "/pkg.Service/*" of m.
func ruleCovers(r AuthzRule, m string) bool {
	if len(r.Methods) == 0 {
		return true
	}

	wildcard := m[:strings.LastIndex(m, "/")+1] + "*"

	return slices.Contains(r.Methods, m) || slices.Contains(r.Methods, wildcard)
}

// isServiceWildcard reports whether m is "/pkg.Service/*".
func isServiceWildcard(m string) bool {
	svc, ok := strings.CutSuffix(m, "/*")

	return ok && len(svc) > 1 && svc[0] == '/' && !strings.ContainsAny(svc[1:], "/*")
}

// authzInterceptors returns the interceptors that check every call, except
// to the health and reflection services, against the policy of
// [WithAuthzPolicy].
func (s *Server) authzInterceptors() (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor) {
	m := authMatcher(nil)

	return selector.UnaryServerInterceptor(s.policy.UnaryInterceptor, m),
		selector.StreamServerInterceptor(s.policy.StreamInterceptor, m)
}
