package egress

import (
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestPolicyControl(t *testing.T) {
	private := Policy{AllowPrivate: true}
	loopback := Policy{Allow: []string{"127.0.0.0/8"}}

	tests := []struct {
		name    string
		address string
		policy  Policy
		allowed bool
	}{
		{"public v4", "8.8.8.8:443", Policy{}, true},
		{"loopback", "127.0.0.1:80", Policy{}, false},
		{"loopback allowed", "127.0.0.1:80", loopback, true},
		{"loopback v6", "[::1]:80", Policy{}, false},
		{"unspecified", "0.0.0.0:80", Policy{}, false},
		{"this network", "0.1.2.3:80", Policy{}, false},
		{"link-local metadata", "169.254.169.254:80", Policy{}, false},
		{"link-local v6", "[fe80::1]:80", Policy{}, false},
		{"multicast", "224.0.0.1:80", Policy{}, false},
		{"broadcast", "255.255.255.255:80", Policy{}, false},
		{"multicast v6", "[ff02::1]:80", Policy{}, false},
		{"test-net-1", "192.0.2.10:80", Policy{}, false},
		{"benchmarking", "198.18.0.1:80", Policy{}, false},
		{"test-net-2", "198.51.100.1:80", Policy{}, false},
		{"test-net-3", "203.0.113.1:80", Policy{}, false},
		{"documentation v6", "[2001:db8::1]:80", Policy{}, false},
		{"6to4", "[2002:7f00:1::]:80", Policy{}, false},
		{"10/8", "10.0.0.5:80", Policy{}, false},
		{"10/8 allowed", "10.0.0.5:80", private, true},
		{"172.16/12", "172.16.0.1:80", Policy{}, false},
		{"172.16/12 allowed", "172.16.0.1:80", private, true},
		{"192.168/16", "192.168.1.1:80", Policy{}, false},
		{"192.168/16 allowed", "192.168.1.1:80", private, true},
		{"cgnat", "100.64.0.1:80", Policy{}, false},
		{"cgnat allowed", "100.64.0.1:80", private, true},
		{"ula", "[fd00::1]:80", Policy{}, false},
		{"ula allowed", "[fd00::1]:80", private, true},
		{"zoned link-local", "[fe80::1%eth0]:80", Policy{}, false},
		{"zoned ula", "[fd00::1%eth0]:80", Policy{}, false},
		{"zoned ula allowed", "[fd00::1%eth0]:80", private, true},
		{"mapped private", "[::ffff:10.0.0.5]:80", Policy{}, false},
		{"mapped private allowed", "[::ffff:10.0.0.5]:80", private, true},
		{"mapped loopback", "[::ffff:127.0.0.1]:80", Policy{}, false},
		{"mapped loopback allowed", "[::ffff:127.0.0.1]:80", loopback, true},
		{"mapped public", "[::ffff:8.8.8.8]:443", Policy{}, true},
		{"nat64 loopback", "[64:ff9b::7f00:1]:80", Policy{}, false},
		{"nat64 public", "[64:ff9b::808:808]:443", Policy{}, true},
		{"nat64 local-use", "[64:ff9b:1::808:808]:443", Policy{}, false},
		{"public on another port than an entry", "8.8.8.8:80", Policy{Allow: []string{"10.0.0.0/8:443"}}, true},
		{"prefix entry on its port", "10.0.0.5:443", Policy{Allow: []string{"10.0.0.0/8:443"}}, true},
		{"prefix entry on another port", "10.0.0.5:80", Policy{Allow: []string{"10.0.0.0/8:443"}}, false},
		{"address entry on its port", "10.0.0.5:443", Policy{Allow: []string{"10.0.0.5:443"}}, true},
		{"repeated entry", "10.0.0.5:8080", Policy{Allow: []string{"10.0.0.5:443", "10.0.0.5:8080"}}, true},
		{"loopback entry on its port", "127.0.0.1:8080", Policy{Allow: []string{"127.0.0.1:8080"}}, true},
		{"loopback entry on another port", "127.0.0.1:22", Policy{Allow: []string{"127.0.0.1:8080"}}, false},
		{"ipv6 entry on its port", "[fd00::1]:443", Policy{Allow: []string{"[fd00::1]:443"}}, true},
		{"ipv6 entry on another port", "[fd00::1]:80", Policy{Allow: []string{"[fd00::1]:443"}}, false},
		{"ipv6 prefix entry on its port", "[fd00::5]:443", Policy{Allow: []string{"[fd00::/8]:443"}}, true},
		{"ipv6 entry without a port", "[fd00::1]:80", Policy{Allow: []string{"fd00::1"}}, true},
		{"port list first", "10.0.0.5:5432", Policy{Allow: []string{"10.0.0.5:5432,6432"}}, true},
		{"port list second", "10.0.0.5:6432", Policy{Allow: []string{"10.0.0.5:5432,6432"}}, true},
		{"port list other", "10.0.0.5:7432", Policy{Allow: []string{"10.0.0.5:5432,6432"}}, false},
		{"range low end", "10.0.5.7:8000", Policy{Allow: []string{"10.0.5.0/24:8000-8099"}}, true},
		{"range high end", "10.0.5.7:8099", Policy{Allow: []string{"10.0.5.0/24:8000-8099"}}, true},
		{"below range", "10.0.5.7:7999", Policy{Allow: []string{"10.0.5.0/24:8000-8099"}}, false},
		{"above range", "10.0.5.7:8100", Policy{Allow: []string{"10.0.5.0/24:8000-8099"}}, false},
		{"ipv6 port list", "[fd00::1]:8443", Policy{Allow: []string{"[fd00::1]:443,8443"}}, true},
		{"not an ip", "not-an-ip:80", Policy{}, false},
		{"address entry", "10.0.0.5:80", Policy{Allow: []string{"10.0.0.5"}}, true},
		{"address entry other address", "10.0.0.6:80", Policy{Allow: []string{"10.0.0.5"}}, false},
		{"address entry v6", "[fd00::1]:80", Policy{Allow: []string{"fd00::1"}}, true},
		{"prefix entry v6", "[fd00::2]:80", Policy{Allow: []string{"fd00::/8"}}, true},
		{"mapped address entry", "[::ffff:10.0.0.5]:80", Policy{Allow: []string{"::ffff:10.0.0.5"}}, true},
		{"mapped address entry v4 dial", "10.0.0.5:80", Policy{Allow: []string{"::ffff:10.0.0.5"}}, true},
		{"mapped address entry other address", "10.0.0.6:80", Policy{Allow: []string{"::ffff:10.0.0.5"}}, false},
		{"mapped prefix entry", "10.1.2.3:80", Policy{Allow: []string{"::ffff:10.1.0.0/112"}}, true},
		{"mapped prefix entry mapped dial", "[::ffff:10.1.2.3]:80", Policy{Allow: []string{"::ffff:10.1.0.0/112"}}, true},
		{"mapped prefix entry outside", "10.2.0.1:80", Policy{Allow: []string{"::ffff:10.1.0.0/112"}}, false},
		{"name entry permits no address", "10.0.0.5:80", Policy{Allow: []string{"crm.corp.example"}}, false},
		{"mixed list", "10.0.0.5:80", Policy{Allow: []string{".corp.example", "10.0.0.0/8"}}, true},
		{"invalid entry ignored", "10.0.0.5:80", Policy{Allow: []string{"10.0.0.1/8"}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.policy.Control(t.Context(), "tcp", tt.address, nil)
			if tt.allowed {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, ErrDenied)
			assert.ErrorContains(t, err, tt.address)
		})
	}
}

func TestPolicyDialer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })

	d := &net.Dialer{ControlContext: Policy{}.Control}

	conn, err := d.Dial("tcp", l.Addr().String())
	if conn != nil {
		_ = conn.Close()
	}

	require.ErrorIs(t, err, ErrDenied)
}

func TestPolicyValidate(t *testing.T) {
	tests := []struct {
		name  string
		allow []string
		bad   string
		valid bool
	}{
		{"empty list", []string{}, "", true},
		{"name", []string{"crm.example.local"}, "", true},
		{"suffix", []string{".corp.example"}, "", true},
		{"ipv4", []string{"10.0.0.1"}, "", true},
		{"ipv6", []string{"fd00::1"}, "", true},
		{"prefix", []string{"10.0.0.0/8"}, "", true},
		{"prefix v6", []string{"fd00::/8"}, "", true},
		{"mixed", []string{"10.0.0.0/8", "fd00::1", "crm.example.local", ".corp.example"}, "", true},
		{"name with digits, hyphen and underscore", []string{"_sip.crm-1.example2"}, "", true},
		{"name ending in a letter after digits", []string{"10.0.0.1.example"}, "", true},
		{"mapped address", []string{"::ffff:10.0.0.5"}, "", true},
		{"mapped prefix", []string{"::ffff:10.0.0.0/104"}, "", true},
		{"short ipv4 form", []string{"127.1"}, "dotted-decimal", false},
		{"ipv4-shaped suffix", []string{".10.0.0.1"}, "dotted-decimal", false},
		{"ipv4 as one number", []string{"2130706433"}, "dotted-decimal", false},
		{"ipv4 with hex part", []string{"0x7f.1"}, "dotted-decimal", false},
		{"ipv4 ending in hex", []string{"127.0.0.0x1"}, "dotted-decimal", false},
		{"ipv4 with octal parts", []string{"010.0.0.1"}, "dotted-decimal", false},
		{"ipv4 in octal", []string{"0177.0.0.1"}, "dotted-decimal", false},
		{"numeric suffix", []string{".1"}, "dotted-decimal", false},
		{"numeric suffix of three labels", []string{".0.0.1"}, "dotted-decimal", false},
		{"leading space", []string{" 10.0.0.1"}, `" 10.0.0.1"`, false},
		{"trailing space", []string{"10.0.0.1 "}, `"10.0.0.1 "`, false},
		{"inner space", []string{"crm corp"}, "crm corp", false},
		{"at sign", []string{"a@b"}, "a@b", false},
		{"percent", []string{"crm.corp.example%00"}, "crm.corp.example%00", false},
		{"empty label", []string{"a..b"}, "a..b", false},
		{"suffix with empty label", []string{"..corp.example"}, "..corp.example", false},
		{"mapped prefix shorter than /96", []string{"::ffff:10.0.0.0/95"}, "/96", false},
		{"empty entry", []string{""}, `""`, false},
		{"prefix not masked", []string{"10.0.0.1/8"}, "10.0.0.0/8", false},
		{"prefix v6 not masked", []string{"fd00::1/8"}, "fd00::/8", false},
		{"prefix bits", []string{"10.0.0.0/33"}, "10.0.0.0/33", false},
		{"prefix of a name", []string{"crm.example/8"}, "crm.example/8", false},
		{"name with port", []string{"db.internal:5432"}, "", true},
		{"suffix with port", []string{".svc.cluster.local:8080"}, "", true},
		{"ipv4 with port", []string{"10.0.5.7:443"}, "", true},
		{"prefix with port", []string{"10.0.5.0/24:8080"}, "", true},
		{"ipv6 with port", []string{"[fd00::1]:443"}, "", true},
		{"ipv6 prefix with port", []string{"[fd00::/8]:443"}, "", true},
		{"max port", []string{"db.internal:65535"}, "", true},
		{"port list", []string{"db.internal:5432,6432"}, "", true},
		{"port range", []string{"10.0.5.0/24:8000-8099"}, "", true},
		{"ipv6 port list", []string{"[fd00::1]:443,8443"}, "", true},
		{"list with a range", []string{".svc.cluster.local:80,8000-8099"}, "", true},
		{"one-port range", []string{"db.internal:80-80"}, "", true},
		{"repeated entry", []string{"db.internal:5432", "db.internal:5432"}, "", true},
		{"reversed range", []string{"db.internal:9000-8000"}, "runs backwards", false},
		{"empty item", []string{"db.internal:5432,,6432"}, `invalid port ""`, false},
		{"trailing comma", []string{"db.internal:5432,"}, `invalid port ""`, false},
		{"space in port list", []string{"db.internal:5432, 6432"}, "contains spaces", false},
		{"range from zero", []string{"db.internal:0-80"}, "invalid port", false},
		{"range past max", []string{"db.internal:80-65536"}, "invalid port", false},
		{"open range", []string{"db.internal:80-"}, "invalid port", false},
		{"range of ranges", []string{"db.internal:80-90-100"}, "invalid port", false},
		{"zero port", []string{"db.internal:0"}, "invalid port", false},
		{"port out of range", []string{"db.internal:65536"}, "invalid port", false},
		{"empty port", []string{"db.internal:"}, "invalid port", false},
		{"port with letters", []string{"db.internal:80x"}, "invalid port", false},
		{"signed port", []string{"db.internal:+80"}, "invalid port", false},
		{"ipv6 zero port", []string{"[fd00::1]:0"}, "invalid port", false},
		{"bracketed ipv6", []string{"[::1]"}, "with ports", false},
		{"bracketed ipv6 prefix", []string{"[fd00::]/8"}, "with ports", false},
		{"bracketed ipv4 with port", []string{"[10.0.0.1]:443"}, "with ports", false},
		{"bad name with port", []string{"a@b:80"}, "a@b:80", false},
		{"bad prefix with port", []string{"10.0.0.1/8:443"}, "10.0.0.0/8", false},
		{"zoned ipv6", []string{"fe80::1%eth0"}, "fe80::1%eth0", false},
		{"wildcard", []string{"*.corp"}, "*.corp", false},
		{"non-ascii", []string{"кирилиця.укр"}, "кирилиця.укр", false},
		{"lone dot", []string{"."}, `"."`, false},
		{"trailing dot", []string{"crm.example.local."}, "crm.example.local.", false},
		{"upper case name", []string{"CRM.example.local"}, "CRM.example.local", false},
		{"upper case suffix", []string{".Corp.Example"}, ".Corp.Example", false},
		{"bad entry after good ones", []string{"10.0.0.0/8", "crm.example.local", "*"}, `"*"`, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Policy{Allow: tt.allow}.Validate()
			if tt.valid {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), "Policy.Allow")
			assert.Contains(t, err.Error(), tt.bad)
		})
	}
}

func TestPolicyValidateQuotesEntryOnce(t *testing.T) {
	for _, e := range []string{"crm.example/8", "10.0.0.0/33", "10.0.0.0/x", "fe80::1%eth0/64", "[::1]", "10.0.0.1/8", "127.1", "a@b"} {
		t.Run(e, func(t *testing.T) {
			err := Policy{Allow: []string{e}}.Validate()
			require.Error(t, err)
			assert.Equal(t, 1, strings.Count(err.Error(), e), err.Error())
		})
	}
}

func TestPolicyAllowsHost(t *testing.T) {
	tests := []struct {
		name  string
		allow []string
		host  string
		want  bool
	}{
		{"exact", []string{"crm.example.local"}, "crm.example.local", true},
		{"normalized", []string{"crm.example.local"}, "CRM.Example.Local.", true},
		{"suffix", []string{".corp.example"}, "a.b.corp.example", true},
		{"suffix normalized", []string{".corp.example"}, "CRM.Corp.Example.", true},
		{"suffix not domain itself", []string{".corp.example"}, "corp.example", false},
		{"suffix not substring", []string{".corp.example"}, "evilcorp.example", false},
		{"exact not subdomain", []string{"crm.example.local"}, "x.crm.example.local", false},
		{"empty list", nil, "crm.example.local", false},
		{"mixed list", []string{"10.0.0.0/8", "fd00::1", "crm.example.local"}, "crm.example.local", true},
		{"address entry is not a name", []string{"10.0.0.5"}, "10.0.0.5", false},
		{"address entry v6 is not a name", []string{"fd00::1"}, "FD00::1", false},
		{"prefix entry is not a name", []string{"10.0.0.0/8"}, "10.0.0.0/8", false},
		{"suffix does not match an ip literal", []string{".0.0.5"}, "10.0.0.5", false},
		{"short ipv4 form", []string{"127.1"}, "127.1", false},
		{"numeric suffix and short ipv4 host", []string{".1"}, "127.1", false},
		{"numeric suffix and hex ipv4 host", []string{".0.0.1"}, "0x7f.0.0.1", false},
		{"numeric suffix and octal ipv4 host", []string{".0.0.1"}, "0177.0.0.1", false},
		{"name entry and short ipv4 host", []string{".example", "crm.example"}, "127.1", false},
		{"invalid entry is not a name", []string{"CRM.example.local"}, "crm.example.local", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Policy{Allow: tt.allow}.AllowsHost(tt.host, 443))
		})
	}
}

func TestPolicyAllowsHostPort(t *testing.T) {
	tests := []struct {
		name  string
		allow []string
		port  uint16
		want  bool
	}{
		{"entry without a port", []string{"crm.example.local"}, 8080, true},
		{"entry on its port", []string{"crm.example.local:8080"}, 8080, true},
		{"entry on another port", []string{"crm.example.local:8080"}, 443, false},
		{"suffix on its port", []string{".example.local:8080"}, 8080, true},
		{"suffix on another port", []string{".example.local:8080"}, 443, false},
		{"repeated entry", []string{"crm.example.local:443", "crm.example.local:8080"}, 8080, true},
		{"port list", []string{"crm.example.local:443,8080"}, 8080, true},
		{"port list other", []string{"crm.example.local:443,8080"}, 80, false},
		{"suffix with a range", []string{".example.local:80,8000-8099"}, 8050, true},
		{"suffix outside the range", []string{".example.local:80,8000-8099"}, 8100, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Policy{Allow: tt.allow}.AllowsHost("crm.example.local", tt.port))
		})
	}
}

func TestParseAllow(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
		bad  string
	}{
		{"empty", "", nil, ""},
		{"only spaces", " \n\t ", nil, ""},
		{"env value", "db.internal:5432,6432 10.0.5.0/24:8000-8099 [fd00::1]:443", []string{"db.internal:5432,6432", "10.0.5.0/24:8000-8099", "[fd00::1]:443"}, ""},
		{"lines", "db.internal:5432\n  .svc.cluster.local:80,8000-8099\n", []string{"db.internal:5432", ".svc.cluster.local:80,8000-8099"}, ""},
		{"bad entry", "db.internal:5432 db.internal:9000-8000", nil, "db.internal:9000-8000"},
		{"entries split by commas", "a.example,b.example", nil, "a.example,b.example"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseAllow(tt.in)
			if tt.bad != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.bad)
				assert.Nil(t, got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
