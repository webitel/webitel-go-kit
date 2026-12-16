package grpcclient

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

func TestWithEgressPolicy_Copies(t *testing.T) {
	newPolicy := func() egress.Policy {
		return egress.Policy{
			Allow: []string{"10.0.0.0/8", "crm.example.local"},
		}
	}

	p := newPolicy()
	opt := WithEgressPolicy(p)
	p.Allow[0] = "0.0.0.0/0"
	p.Allow[1] = ".example"

	var o options
	opt(&o)
	assert.Equal(t, newPolicy(), *o.egress)
}
