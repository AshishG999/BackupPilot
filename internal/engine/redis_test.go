package engine

import "testing"

func TestParseRedisURL(t *testing.T) {
	cases := []struct {
		url, host, user, pass, db, ssl string
		port                           int
	}{
		{"redis://cache:6380/2", "cache", "", "", "2", "", 6380},
		{"redis://:s3cret@cache", "cache", "", "s3cret", "", "", 6379},
		{"redis://s3cret@cache", "cache", "", "s3cret", "", "", 6379},
		{"redis://backup:pw@cache:6379/0", "cache", "backup", "pw", "0", "", 6379},
		{"rediss://default:pw@x.cloud:25061", "x.cloud", "default", "pw", "", "verify", 25061},
		{"rediss://x.cloud?ssl_cert_reqs=none", "x.cloud", "", "", "", "require", 6379},
	}
	for _, tc := range cases {
		c := &Conn{Engine: "redis", Mode: "url", URL: tc.url}
		if err := ParseURL(c); err != nil {
			t.Fatalf("%s: %v", tc.url, err)
		}
		if c.Host != tc.host || c.Port != tc.port || c.Username != tc.user || c.Password != tc.pass || c.Database != tc.db || c.SSLMode != tc.ssl {
			t.Errorf("%s: got %+v", tc.url, c)
		}
	}
	if err := ParseURL(&Conn{Engine: "redis", Mode: "url", URL: "postgres://x"}); err == nil {
		t.Error("wrong scheme accepted")
	}
	if _, err := redisDBNumber("abc"); err == nil {
		t.Error("non-numeric db accepted")
	}
}
