package preflight

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	apiv2 "github.com/wandb/operator/api/v2"
)

const (
	externalClickHouseTimeout      = 10 * time.Second
	minimumOLAPClickHouseVersion   = "26.2.0"
	minimumOLAPServerManifest      = "0.81.0"
	clickHouseProtocolNative       = "native"
	clickHouseProtocolHTTP         = "http"
	defaultClickHouseNativePort    = "9000"
	defaultClickHouseNativeTLSPort = "9440"
	defaultClickHouseHTTPPort      = "8123"
	defaultClickHouseHTTPTLSPort   = "8443"
)

var (
	// The body is server-controlled and lands in CR status, so keep only ClickHouse's error code and name.
	clickHouseErrorName = regexp.MustCompile(`(?s)Code: (\d+)\..*\(([A-Z_]+)\)`)
	clickHouseVersion   = regexp.MustCompile(`^\s*(\d+\.\d+(?:\.\d+)?)`)
	olapClickHouseMin   = semver.MustParse(minimumOLAPClickHouseVersion)
	olapManifestMin     = semver.MustParse(minimumOLAPServerManifest)
)

func externalClickHouseVariantCheck(
	name string,
	variantName VariantName,
	run func(context.Context, *apiv2.ClickHouseConnection, Env) Result,
) Check {
	check := typedCheck(name, "spec.clickhouse.*.externalClickhouse",
		TypeConnection, []ResourceReq{ReqReadOnly}, run)
	check.Variant = &CheckVariant{Group: VariantGroupClickHouseBackend, Name: variantName}
	return check
}

// RunExternalClickHouseNonReplicatedCheck validates the non-replicated external ClickHouse variant. Replication may
// be Secret-backed, so selection happens after resolution rather than in typedVariantCheck's CR-only selector.
func RunExternalClickHouseNonReplicatedCheck(ctx context.Context, conn *apiv2.ClickHouseConnection, env Env) Result {
	expected := false
	return runExternalClickHouseCheck(ctx, conn, env, ExternalClickHouseNonReplicatedCheck, &expected)
}

// RunExternalClickHouseReplicatedCheck validates the replicated external ClickHouse variant.
func RunExternalClickHouseReplicatedCheck(ctx context.Context, conn *apiv2.ClickHouseConnection, env Env) Result {
	expected := true
	return runExternalClickHouseCheck(ctx, conn, env, ExternalClickHouseReplicatedCheck, &expected)
}

// RunExternalClickHouseCheck is retained for callers of the original combined check. New callers should run both
// registered variant checks; one will run and the other will report skipped.
func RunExternalClickHouseCheck(ctx context.Context, conn *apiv2.ClickHouseConnection, env Env) Result {
	return runExternalClickHouseCheck(ctx, conn, env, ExternalClickHouseCheck, nil)
}

func runExternalClickHouseCheck(
	ctx context.Context,
	conn *apiv2.ClickHouseConnection,
	env Env,
	checkName string,
	expectedReplicated *bool,
) Result {
	fields := map[string]apiv2.ValueOrSecret{
		"url":         conn.URL,
		"host":        conn.Host,
		"httpPort":    conn.HTTPPort,
		"httpScheme":  conn.HTTPScheme,
		"tcpPort":     conn.TCPPort,
		"database":    conn.Database,
		"username":    conn.Username,
		"password":    conn.Password,
		"replicated":  conn.Replicated,
		"clusterName": conn.ClusterName,
	}
	v, err := resolveFields(ctx, env.Resolve, fields)
	if err != nil {
		return resolveFailure(checkName, err)
	}
	redactions := clickHouseResolvedSecretValues(fields, v)
	redactions = append(redactions, v["password"])

	replicated := false
	if s := strings.TrimSpace(v["replicated"]); s != "" {
		if replicated, err = strconv.ParseBool(s); err != nil {
			return NewResult(checkName, OutcomeFail,
				redact(fmt.Sprintf("replicated %q must be true or false", s), redactions...))
		}
	}
	if expectedReplicated != nil && replicated != *expectedReplicated {
		variant := VariantClickHouseExternalNonReplicated
		if *expectedReplicated {
			variant = VariantClickHouseExternalReplicated
		}
		return NewResult(checkName, OutcomeSkipped,
			fmt.Sprintf("variant %q is not selected for group %q", variant, VariantGroupClickHouseBackend))
	}
	if replicated && strings.TrimSpace(v["clusterName"]) == "" {
		return NewResult(checkName, OutcomeFail,
			redact("clusterName is required when replicated is true", redactions...))
	}

	endpoint, err := clickHouseEndpoints(v)
	if err != nil {
		return NewResult(checkName, OutcomeFail, redact(err.Error(), redactions...))
	}
	redactions = append(redactions, endpoint.password)

	ctx, cancel := context.WithTimeout(ctx, externalClickHouseTimeout)
	defer cancel()
	ch := clickHouseHTTP{
		base:     endpoint.httpBase,
		user:     endpoint.user,
		password: endpoint.password,
		database: endpoint.database,
	}

	// The database header makes ClickHouse reject a missing database, which the operator never creates.
	rawVersion, err := ch.query(ctx, "SELECT version()", nil)
	if err != nil {
		return NewResult(checkName, OutcomeFail,
			redact(fmt.Sprintf("query %s: %v", endpoint.httpBase.Host, err), redactions...),
			WithFailureKind(clickHouseConnectionFailureKind(err)))
	}
	if replicated {
		n, err := ch.query(ctx, "SELECT count() FROM system.clusters WHERE cluster = {cluster:String}",
			map[string]string{"cluster": strings.TrimSpace(v["clusterName"])})
		if err != nil {
			return NewResult(checkName, OutcomeFail,
				redact(fmt.Sprintf("list clusters: %v", err), redactions...),
				WithFailureKind(clickHouseConnectionFailureKind(err)))
		}
		if n == "0" {
			return NewResult(checkName, OutcomeFail,
				redact(fmt.Sprintf("cluster %q is not defined in system.clusters", v["clusterName"]), redactions...))
		}
		if _, err := ch.query(ctx, "SELECT count() FROM system.zookeeper WHERE path = '/'", nil); err != nil {
			return NewResult(checkName, OutcomeFail,
				redact(fmt.Sprintf("replicated tables need Keeper/ZooKeeper, which is not reachable: %v", err), redactions...),
				WithFailureKind(clickHouseConnectionFailureKind(err)))
		}
	}
	if endpoint.probeNative {
		if err := probeClickHouseNative(ctx, endpoint.nativeHost, endpoint.nativePort, endpoint.nativeTLS); err != nil {
			return NewResult(checkName, OutcomeFail,
				redact(fmt.Sprintf("native protocol port: %v", err), redactions...),
				WithFailureKind(connectFailureKind(err)))
		}
	}

	result := evaluateClickHouseCompatibility(checkName, rawVersion, env.Wandb)
	if result.Outcome != OutcomePass {
		return result
	}
	result.Message += fmt.Sprintf("; connector protocol %s; TLS %t", endpoint.protocol, endpoint.tls)
	return result
}

func clickHouseResolvedSecretValues(
	fields map[string]apiv2.ValueOrSecret,
	resolved map[string]string,
) []string {
	redactions := make([]string, 0, len(fields))
	for name, field := range fields {
		if field.SecretKeyRef() == nil {
			continue
		}
		value := resolved[name]
		redactions = appendClickHouseRedactions(redactions, value)
		if name != "url" {
			continue
		}
		u, err := url.Parse(strings.TrimSpace(value))
		if err != nil {
			continue
		}
		redactions = appendClickHouseRedactions(redactions, u.Scheme, u.Host, u.Hostname(), u.Port())
		if u.User != nil {
			redactions = appendClickHouseRedactions(redactions, u.User.Username())
			if password, ok := u.User.Password(); ok {
				redactions = appendClickHouseRedactions(redactions, password)
			}
		}
		for _, values := range u.Query() {
			redactions = appendClickHouseRedactions(redactions, values...)
		}
	}
	return redactions
}

func appendClickHouseRedactions(redactions []string, values ...string) []string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		for _, candidate := range []string{value, trimmed, strings.ToLower(trimmed)} {
			if candidate == "" {
				continue
			}
			seen := false
			for _, existing := range redactions {
				if candidate == existing {
					seen = true
					break
				}
			}
			if !seen {
				redactions = append(redactions, candidate)
			}
		}
	}
	return redactions
}

type clickHouseEndpointConfig struct {
	httpBase                 *url.URL
	nativeHost, nativePort   string
	user, password, database string
	protocol                 string
	tls, nativeTLS           bool
	probeNative              bool
}

// clickHouseEndpoints treats URL as the connector configuration and verifies that its host and selected port agree
// with the decomposed fields published to other W&B applications. Native and HTTP transports may use different TLS
// settings, so a native URL's TLS option applies only to the native probe.
func clickHouseEndpoints(v map[string]string) (*clickHouseEndpointConfig, error) {
	host := strings.TrimSpace(v["host"])
	httpPort := strings.TrimSpace(v["httpPort"])
	tcpPort := strings.TrimSpace(v["tcpPort"])
	httpScheme, err := normalizeClickHouseHTTPScheme(v["httpScheme"])
	if err != nil {
		return nil, err
	}
	endpoint := &clickHouseEndpointConfig{
		nativeHost: host,
		nativePort: tcpPort,
		user:       v["username"],
		password:   v["password"],
		database:   v["database"],
		protocol:   clickHouseProtocolNative,
	}

	raw := strings.TrimSpace(v["url"])
	if raw == "" {
		if host == "" {
			return nil, errors.New("host is required unless url is configured")
		}
		if !validPort(httpPort) {
			return nil, fmt.Errorf("httpPort %q must be an integer between 1 and 65535", httpPort)
		}
		if tcpPort != "" && !validPort(tcpPort) {
			return nil, fmt.Errorf("tcpPort %q must be an integer between 1 and 65535", tcpPort)
		}
		if httpScheme == "" {
			httpScheme = "http"
		}
		endpoint.httpBase = &url.URL{Scheme: httpScheme, Host: net.JoinHostPort(host, httpPort)}
		endpoint.probeNative = tcpPort != ""
		return endpoint, nil
	}

	// url.Parse errors can echo credentials, so validation errors intentionally never include raw.
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("url is not a valid absolute ClickHouse URL")
	}
	if endpoint.user == "" && u.User != nil {
		endpoint.user = u.User.Username()
	}
	if endpoint.password == "" && u.User != nil {
		if p, ok := u.User.Password(); ok {
			endpoint.password = p
		}
	}
	if host != "" && !strings.EqualFold(strings.Trim(host, "[]"), u.Hostname()) {
		return nil, fmt.Errorf("url host does not match host %q", host)
	}
	if host == "" {
		host = u.Hostname()
		endpoint.nativeHost = host
	}

	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if httpScheme != "" && httpScheme != strings.ToLower(u.Scheme) {
			return nil, fmt.Errorf("httpScheme %q does not match URL scheme %q", httpScheme, u.Scheme)
		}
		endpoint.protocol = clickHouseProtocolHTTP
		endpoint.tls = strings.EqualFold(u.Scheme, "https")
		urlPort := u.Port()
		if urlPort == "" {
			if endpoint.tls {
				urlPort = "443"
			} else {
				urlPort = "80"
			}
		}
		if httpPort != "" && httpPort != urlPort {
			return nil, fmt.Errorf("url port %s does not match httpPort %s for protocol http", urlPort, httpPort)
		}
		if !validPort(urlPort) {
			return nil, fmt.Errorf("url port %q must be an integer between 1 and 65535", urlPort)
		}
		if tcpPort != "" && !validPort(tcpPort) {
			return nil, fmt.Errorf("tcpPort %q must be an integer between 1 and 65535", tcpPort)
		}
		base := *u
		base.User = nil
		endpoint.httpBase = &base
		return endpoint, nil

	case "clickhouse", "clickhouse-sql":
		if endpoint.database == "" {
			if database, err := url.PathUnescape(strings.TrimPrefix(u.EscapedPath(), "/")); err == nil {
				endpoint.database = database
			}
		}
		query := u.Query()
		endpoint.protocol = strings.ToLower(strings.TrimSpace(query.Get("protocol")))
		if endpoint.protocol == "" {
			endpoint.protocol = clickHouseProtocolNative
		}
		if endpoint.protocol != clickHouseProtocolNative && endpoint.protocol != clickHouseProtocolHTTP {
			return nil, fmt.Errorf("url protocol %q must be native or http", endpoint.protocol)
		}
		endpoint.tls = true // Matches the W&B connector default when the query omits tls.
		if rawTLS := strings.TrimSpace(query.Get("tls")); rawTLS != "" {
			if endpoint.tls, err = strconv.ParseBool(rawTLS); err != nil {
				return nil, fmt.Errorf("url tls %q must be true or false", rawTLS)
			}
		}

		urlPort := u.Port()
		if urlPort == "" {
			urlPort = defaultClickHousePort(endpoint.protocol, endpoint.tls)
		}
		if !validPort(urlPort) {
			return nil, fmt.Errorf("url port %q must be an integer between 1 and 65535", urlPort)
		}
		selectedPort, selectedName := tcpPort, "tcpPort"
		if endpoint.protocol == clickHouseProtocolHTTP {
			selectedPort, selectedName = httpPort, "httpPort"
		}
		if selectedPort != "" && selectedPort != urlPort {
			return nil, fmt.Errorf("url port %s does not match %s %s for protocol %s",
				urlPort, selectedName, selectedPort, endpoint.protocol)
		}

		if endpoint.protocol == clickHouseProtocolHTTP && httpPort == "" {
			httpPort = urlPort
		}
		if !validPort(httpPort) {
			return nil, fmt.Errorf("httpPort %q must be an integer between 1 and 65535", httpPort)
		}
		if endpoint.protocol == clickHouseProtocolNative && tcpPort == "" {
			tcpPort = urlPort
			endpoint.nativePort = tcpPort
		}
		if tcpPort != "" && !validPort(tcpPort) {
			return nil, fmt.Errorf("tcpPort %q must be an integer between 1 and 65535", tcpPort)
		}

		if httpScheme == "" {
			httpScheme = "http"
			if endpoint.protocol == clickHouseProtocolHTTP && endpoint.tls ||
				endpoint.protocol == clickHouseProtocolNative && httpPort == defaultClickHouseHTTPTLSPort {
				httpScheme = "https"
			}
		} else if endpoint.protocol == clickHouseProtocolHTTP && (httpScheme == "https") != endpoint.tls {
			return nil, fmt.Errorf("httpScheme %q does not match connector TLS %t for protocol http",
				httpScheme, endpoint.tls)
		}
		endpoint.httpBase = &url.URL{Scheme: httpScheme, Host: net.JoinHostPort(host, httpPort)}
		endpoint.probeNative = endpoint.protocol == clickHouseProtocolNative
		endpoint.nativeTLS = endpoint.probeNative && endpoint.tls
		return endpoint, nil
	default:
		return nil, fmt.Errorf("url scheme %q must be http, https, clickhouse, or clickhouse-sql", u.Scheme)
	}
}

func normalizeClickHouseHTTPScheme(raw string) (string, error) {
	scheme := strings.ToLower(strings.TrimSpace(raw))
	switch scheme {
	case "", "http", "https":
		return scheme, nil
	default:
		return "", fmt.Errorf("httpScheme %q must be http or https", scheme)
	}
}

func defaultClickHousePort(protocol string, tlsEnabled bool) string {
	if protocol == clickHouseProtocolHTTP {
		if tlsEnabled {
			return defaultClickHouseHTTPTLSPort
		}
		return defaultClickHouseHTTPPort
	}
	if tlsEnabled {
		return defaultClickHouseNativeTLSPort
	}
	return defaultClickHouseNativePort
}

func probeClickHouseNative(ctx context.Context, host, port string, tlsEnabled bool) error {
	if host == "" || !validPort(port) {
		return errors.New("native protocol requires a host and valid tcpPort")
	}
	address := net.JoinHostPort(host, port)
	var (
		conn net.Conn
		err  error
	)
	if tlsEnabled {
		conn, err = (&tls.Dialer{
			NetDialer: preflightDialer,
			Config: &tls.Config{
				ServerName: host,
				MinVersion: tls.VersionTLS13,
			},
		}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = preflightDialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return err
	}
	return conn.Close()
}

func evaluateClickHouseCompatibility(checkName, rawVersion string, wandb *apiv2.WandbAppSpec) Result {
	version, err := parseClickHouseVersion(rawVersion)
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeUnknown, Message: err.Error()}
	}
	result := Result{Check: checkName, Outcome: OutcomePass, Message: "clickhouse " + version.String()}
	if wandb == nil || strings.TrimSpace(wandb.Version) == "" {
		result.Message += "; warning: target server manifest version is unavailable, so OLAP compatibility was not evaluated"
		return result
	}

	target, err := semver.NewVersion(strings.TrimSpace(wandb.Version))
	if err != nil {
		result.Message += fmt.Sprintf("; warning: target server manifest version %q is not semver, so OLAP compatibility was not evaluated", wandb.Version)
		return result
	}
	if target.LessThan(olapManifestMin) || !version.LessThan(olapClickHouseMin) {
		result.Message += fmt.Sprintf("; compatible with target server manifest %s", target)
		return result
	}

	message := fmt.Sprintf("ClickHouse %s is below %s, required for OLAP with target server manifest %s",
		version, minimumOLAPClickHouseVersion, target)
	if clickHouseOLAPEnabled(wandb) {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: message}
	}
	result.Message += "; warning: " + message + "; no OLAP flag is enabled"
	return result
}

func parseClickHouseVersion(raw string) (*semver.Version, error) {
	match := clickHouseVersion.FindStringSubmatch(raw)
	if len(match) != 2 {
		return nil, fmt.Errorf("cannot parse ClickHouse version %q", strings.TrimSpace(raw))
	}
	version, err := semver.NewVersion(match[1])
	if err != nil {
		return nil, fmt.Errorf("cannot parse ClickHouse version %q", strings.TrimSpace(raw))
	}
	return version, nil
}

// clickHouseOLAPEnabled recognizes first-class feature flags and converted v1 env flags. The CR intentionally keeps
// features and legacy overrides open-ended, so matching the feature family is more durable than naming one release's
// spelling. Secret/config-map-backed legacy flags are treated as enabled because their value is not available here.
func clickHouseOLAPEnabled(wandb *apiv2.WandbAppSpec) bool {
	for name, enabled := range wandb.Features {
		if enabled && isClickHouseOLAPFlag(name) {
			return true
		}
	}
	for _, override := range wandb.LegacyOverrides {
		for _, env := range override.Env {
			if !isClickHouseOLAPFlag(env.Name) {
				continue
			}
			if env.ValueFrom != nil {
				return true
			}
			switch strings.ToLower(strings.TrimSpace(env.Value)) {
			case "", "0", "false", "no", "off", "disabled":
			default:
				return true
			}
		}
	}
	return false
}

func isClickHouseOLAPFlag(name string) bool {
	normalized := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(name), "-", "_"))
	return strings.Contains(normalized, "OLAP") || strings.Contains(normalized, "RUNS_ACCELERATOR")
}

type clickHouseHTTP struct {
	base                     *url.URL
	user, password, database string
}

// query runs q over the HTTP interface; params bind to {name:Type} placeholders so values are never spliced into SQL.
func (c clickHouseHTTP) query(ctx context.Context, q string, params map[string]string) (string, error) {
	u := *c.base
	values := u.Query()
	for k, val := range params {
		values.Set("param_"+k, val)
	}
	u.RawQuery = values.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(q))
	if err != nil {
		return "", err
	}
	if c.user != "" {
		req.Header.Set("X-ClickHouse-User", c.user)
	}
	if c.password != "" {
		req.Header.Set("X-ClickHouse-Key", c.password)
	}
	if c.database != "" {
		req.Header.Set("X-ClickHouse-Database", c.database)
	}
	resp, err := preflightHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	text := strings.TrimSpace(string(body))
	if resp.StatusCode != http.StatusOK {
		return "", clickHouseError(resp.StatusCode, text)
	}
	return text, nil
}

func clickHouseError(status int, body string) error {
	return &clickHouseResponseError{status: status, body: body}
}

type clickHouseResponseError struct {
	status int
	body   string
}

func (e *clickHouseResponseError) Error() string {
	if match := clickHouseErrorName.FindStringSubmatch(e.body); match != nil {
		return fmt.Sprintf("HTTP %d: code %s (%s)", e.status, match[1], match[2])
	}
	return fmt.Sprintf("HTTP %d", e.status)
}

func clickHouseConnectionFailureKind(err error) FailureKind {
	var responseError *clickHouseResponseError
	if errors.As(err, &responseError) {
		return FailureRejected
	}
	return connectFailureKind(err)
}
