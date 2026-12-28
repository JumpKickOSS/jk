package secrets

import (
	"slices"
	"strings"
	"testing"
)

// The decisions on a .env file's variables: what of each is masked. "" in masked is the whole value.
// (Tokens are put together here so that no scanner takes this file for a leak.)
func TestOf(t *testing.T) {
	const all = ""
	jwt := "eyJ" + "hbGciOiJIUzI1NiJ9.eyJ" + "zdWIiOiIxIn0.c2lnbmF0dXJl"
	for _, tc := range []struct {
		name, value string
		masked      []string // pieces of value of which nothing is left
		shown       []string // texts left as they are
	}{
		// A name that says so: the value whatever it is.
		{"API_KEY", "backend", []string{all}, nil},
		{"DB_PASSWORD", "postgres", []string{all}, nil},
		{"SESSION_SECRET", "change-me", []string{all}, nil},
		{"SSL_KEY_FILE", "certs/server.pem", []string{all}, nil},
		{"dbPw", "letmein", []string{all}, nil},

		// Ordinary words, names, paths, hosts, ports, versions, settings.
		{"COMPOSE_PROJECT_NAME", "backend", nil, []string{all, "backend/b_test.go"}},
		{"MODE", "development", nil, []string{all}},
		{"DB_HOST", "localhost:5432", nil, []string{all, "localhost"}},
		{"REDIS_HOSTS", "10.0.0.1:6379,10.0.0.2:6379", nil, []string{all}},
		{"LISTEN", "[fe80::1ff:fe23:4567:890a]:8080", nil, []string{all}},
		{"API_URL", "https://api.example.com:8443/v1/@scope/pkg?page=2", nil, []string{all, "example"}},
		{"DB_URL", "jdbc:postgresql://db.internal:5432/orders", nil, []string{all, "orders"}},
		{"MONGO", "mongodb://db1.example:27017,db2.example:27017/shop?replicaSet=rs0", nil, []string{all}},
		{"DATA_DIR", "/var/lib/application-data/v2", nil, []string{all}},
		{"WIN_DIR", `C:\Users\someone\AppData\Local\MyApplication2024`, nil, []string{all}},
		{"REL_DIR", "../shared/node_modules/.bin", nil, []string{all}},
		{"IMAGE", "registry.example.com/team/backend-service:1.27.3-alpine3.21", nil, []string{all}},
		{"JAVA_OPTS", "-Xmx512m -Dspring.profiles.active=integration", nil, []string{all, "integration"}},
		{"ROLE", "arn:aws:iam::123456789012:role/DeployBackendService", nil, []string{all}},
		{"PLATFORM", "x86_64-unknown-linux-gnu", nil, []string{all}},
		{"TITLE", "Basic authentication service", nil, []string{all, "authentication"}},
		{"MAIL_FROM", "no-reply@example.com", nil, []string{all}},
		{"RELEASED", "2026-12-27T10:15:00Z", nil, []string{all}},
		{"BUCKET", "mycompanybackendservices", nil, []string{all}},
		{"SERVICE", "OrderManagementServiceV2", nil, []string{all}},
		{"SORT", "?sort_key=created", nil, []string{all, "created"}},
		{"HOME", "/srv/8f14e45fceea167a5a36dedd4bea2543", nil, []string{all}},

		// A login in a URL.
		{"DATABASE_URL", "postgres://app:hunter2x@db.example/orders", []string{"hunter2x", "app:hunter2x"}, []string{"orders", "db.example"}},
		{"DATABASE_URL", "postgres://postgres:postgres@localhost:5432/postgres", []string{"postgres:postgres"}, []string{"postgres/store.go", "localhost"}},
		{"CACHE_URL", "redis://:s3cr3t-pw@cache:6379/0", []string{"s3cr3t-pw"}, []string{"cache"}},
		{"AMQP", "amqp://u:pw@mq/x", []string{"//u:pw@"}, []string{"mq/x"}},
		{"AMQP", "amqp://svc:pa%24%24word@mq", []string{"pa%24%24word"}, nil},
		{"DATABASE_URL", "mysql://app:pa/ss#word@db/x", []string{"pa/ss#word"}, []string{"db/x"}},
		{"MONGO", "mongodb://app:letmein@h1:27017,h2:27017/shop", []string{"letmein"}, []string{"h2:27017/shop"}},
		{"GIT_URL", "https://" + "ghp_" + "abcdefghijklmnopqrst0123456789@github.com/x/y", []string{"ghp_" + "abcdefghijklmnopqrst0123456789"}, []string{"github.com/x/y"}},
		{"SENTRY", "https://0123456789abcdef0123456789abcdef@o1.ingest.example/42", []string{"0123456789abcdef0123456789abcdef"}, []string{"ingest.example"}},

		// What a credential's name is set to inside a value.
		{"CONN", "Server=db;User Id=app;Password=letmein;", []string{"letmein"}, []string{"Server=db"}},
		{"CONN", "host=db password=abc dbname=x", []string{"password=abc"}, []string{"dbname=x"}},
		{"CALLBACK", "https://x.example/hook?token=letmein&page=2", []string{"letmein"}, []string{"x.example/hook"}},
		{"SETTINGS", `{"region":"eu-west-1","clientSecret":"letmein"}`, []string{"letmein"}, []string{"eu-west-1"}},
		{"HEADER", "Authorization: Basic dXNlcjpwYXNz==", []string{"dXNlcjpwYXNz=="}, []string{"Authorization"}},

		// Known forms.
		{"GH", "ghp_" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", []string{all}, nil},
		{"AWS_ID", "AKIA" + "IOSFODNNEXAMPLE", []string{all}, nil},
		{"SLACK", "xoxb-" + "1111-2222-abcdefgh", []string{all}, nil},
		{"STRIPE", "sk_" + "test_abcdefgh", []string{all}, nil},
		{"ID", jwt, []string{all}, nil},
		{"PEM", "-----BEGIN RSA PRIVATE KEY-----\nMIIabcdef\nqwerty\n-----END RSA PRIVATE KEY-----", []string{all, "MIIabcdef", "qwerty"}, nil},

		// Long random strings.
		{"CLIENT", "8f14e45fceea167a5a36dedd4bea2543", []string{all}, nil},
		{"CLIENT", "3F2504E0-4F89-41D3-9A0C-0305E82C3301", []string{all}, nil},
		{"CLIENT", "q7Zp2LxVb9TnR4sW", []string{all}, nil},
		{"CLIENT", "k3v9x2m7q1z8", []string{all}, nil},
		{"CLIENT", "nJ5+/tQ8wEr/2Zx0Kf+LmP7a==", []string{all}, nil},
		{"CLIENT", "aB3-x9Z-q1W-7pL-0Kd", []string{all}, nil},
		{"CLIENT", "xkqzvbnmwrtplksd", []string{all}, nil},
		{"WEBHOOK", "https://hooks.example/services/T01ABCDEF/B01ABCDEF/x8Jk2LmQ9pRt4VwZ7yNc3bHd", []string{"x8Jk2LmQ9pRt4VwZ7yNc3bHd"}, []string{"hooks.example/services"}},
		{"MOUNT", "/run/secrets/x8Jk2LmQ9pRt4VwZ7yNc3bHd/data", []string{"x8Jk2LmQ9pRt4VwZ7yNc3bHd"}, []string{"/run/secrets/"}},
	} {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			set := New(Of(tc.name, tc.value)...)
			for _, m := range tc.masked {
				if m == all {
					m = tc.value
				}
				if got := set.String("a " + m + " b"); got != "a "+Mask+" b" {
					t.Errorf("%q is let through as %q (held: %q)", m, got, set.now().values)
				}
			}
			if got := set.String(tc.value); len(tc.masked) > 0 && slices.ContainsFunc(tc.masked, func(m string) bool { return strings.Contains(got, m) && m != all }) {
				t.Errorf("the value reads %q", got)
			}
			for _, s := range tc.shown {
				if s == all {
					s = tc.value
				}
				if got := set.String(s); got != s {
					t.Errorf("%q reads %q (held: %q)", s, got, set.now().values)
				}
			}
		})
	}
}
