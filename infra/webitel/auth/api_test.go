package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

type (
	genServicesInfo map[string]genServices
	genServices     struct {
		ObjClass           string
		AdditionalLicenses []string
		WebitelMethods     map[string]genMethod
	}
	genMethod struct {
		HttpBindings []*genBinding
		Access       int
		Input        string
		Output       string
	}
	genBinding struct{ Path, Method string }
)

var testAPI = genServicesInfo{
	"Forms": {
		ObjClass:           "forms",
		AdditionalLicenses: []string{"AUDIT"},
		WebitelMethods: map[string]genMethod{
			"Create": {Access: 0, Input: "CreateRequest", HttpBindings: []*genBinding{{Path: "/forms", Method: "post"}}},
			"Search": {Access: 1},
			"Update": {Access: 2},
			"Delete": {Access: 3},
			"Bad":    {Access: 7},
		},
	},
	"NoClass": {WebitelMethods: map[string]genMethod{"Do": {Access: 1}}},
}

func (s genServicesInfo) Rule(service, method string) (class string, licenses []string, action int, ok bool) {
	svc, ok := s[service]
	if !ok || svc.ObjClass == "" {
		return "", nil, 0, false
	}
	m, ok := svc.WebitelMethods[method]
	if !ok {
		return "", nil, 0, false
	}

	return svc.ObjClass, svc.AdditionalLicenses, m.Access, true
}

func TestLookup(t *testing.T) {
	tests := []struct {
		method string
		want   rule
		ok     bool
	}{
		{"/webitel.audit.Forms/Create", rule{"forms", []string{"AUDIT"}, ActionCreate}, true},
		{"/webitel.audit.Forms/Search", rule{"forms", []string{"AUDIT"}, ActionRead}, true},
		{"/Forms/Update", rule{"forms", []string{"AUDIT"}, ActionUpdate}, true},
		{"/webitel.audit.Forms/Delete", rule{"forms", []string{"AUDIT"}, ActionDelete}, true},
		{"/webitel.audit.Forms/Bad", rule{}, false},
		{"/webitel.audit.Forms/Missing", rule{}, false},
		{"/webitel.audit.Unknown/Create", rule{}, false},
		{"/webitel.audit.NoClass/Do", rule{}, false},
		{"garbage", rule{}, false},
		{"", rule{}, false},
	}

	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			got, ok := lookup(testAPI, tt.method)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}
