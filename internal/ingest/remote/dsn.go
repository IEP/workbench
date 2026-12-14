package remote

import (
	"slices"
	"strconv"
	"strings"
)

// dbParams is what a database connection connects with.
type dbParams struct {
	Host string
	// The checked addresses to connect to, tried in order (none: connect by host name).
	HostAddrs []string
	Port      int64
	Database  string
	User      string
	Password  string
}

// connectTimeout bounds connecting to a database, in seconds.
const connectTimeout = 10

// postgresDSN is a libpq key=value connection string: every value single-quoted with \ and ' escaped,
// so no value can add or change a key.
func postgresDSN(p dbParams) string {
	quote := func(s string) string {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
	}
	host := []string{"host=" + quote(p.Host)}
	if len(p.HostAddrs) > 0 {
		// libpq tries each hostaddr in turn and keeps host for TLS (SNI, certificate name); the two lists
		// pair up, so host is repeated once per address.
		hosts := make([]string, len(p.HostAddrs))
		for i := range hosts {
			hosts[i] = p.Host
		}
		host = []string{"host=" + quote(strings.Join(hosts, ",")), "hostaddr=" + quote(strings.Join(p.HostAddrs, ","))}
	}
	return strings.Join(append(host,
		"port="+quote(strconv.FormatInt(p.Port, 10)),
		"dbname="+quote(p.Database),
		"user="+quote(p.User),
		"password="+quote(p.Password),
		"connect_timeout="+quote(strconv.Itoa(connectTimeout)),
	), " ")
}

// mysqlDSN is the MySQL extension's key=value connection string to host (a checked address, or the
// host name): values double-quoted with \ and " escaped (the only escapes it reads), so no value can add
// or change a key.
func mysqlDSN(p dbParams, host string) string {
	quote := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}
	return strings.Join([]string{
		"host=" + quote(host),
		"port=" + strconv.FormatInt(p.Port, 10),
		"database=" + quote(p.Database),
		"user=" + quote(p.User),
		"password=" + quote(p.Password),
	}, " ")
}

// redactor removes secrets from messages DuckDB returns: its connection errors repeat the whole
// connection string, password included.
type redactor []string

// with adds values to hide (empty ones are ignored).
func (r redactor) with(values ...string) redactor {
	for _, v := range values {
		if v != "" {
			r = append(r, v)
		}
	}
	return r
}

func (r redactor) redact(msg string) string {
	// Longest first: a connection string contains the password.
	vs := slices.Clone(r)
	slices.SortFunc(vs, func(a, b string) int { return len(b) - len(a) })
	for _, v := range vs {
		msg = strings.ReplaceAll(msg, v, "***")
	}
	return msg
}
