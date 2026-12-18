package preflight

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/go-sql-driver/mysql"
	apiv2 "github.com/wandb/operator/api/v2"
)

const (
	externalMysqlTimeout        = 10 * time.Second
	preflightMysqlNetwork       = "preflight-tcp"
	expectedMysqlCharset        = "utf8mb4"
	expectedMysqlCollation      = "utf8mb4_general_ci"
	minimumExternalMysqlVersion = "8.0.0"
)

var (
	mysqlVersionPrefix       = regexp.MustCompile(`^\s*\d+\.\d+(?:\.\d+)?`)
	mysqlMinimumVersion      = semver.MustParse(minimumExternalMysqlVersion)
	mysqlMigrationPrivileges = []string{
		"ALTER",
		"CREATE",
		"DELETE",
		"DROP",
		"INDEX",
		"INSERT",
		"REFERENCES",
		"SELECT",
		"UPDATE",
	}
)

type externalMysqlMetadata struct {
	version           string
	partialRevokes    bool
	serverCharset     string
	serverCollation   string
	databaseCharset   string
	databaseCollation string
	grants            []string
}

func init() {
	mysql.RegisterDialContext(preflightMysqlNetwork, func(ctx context.Context, address string) (net.Conn, error) {
		return preflightDialer.DialContext(ctx, "tcp", address)
	})
}

func RunExternalMysqlCheck(ctx context.Context, conn *apiv2.MysqlConnection, env Env) Result {
	v, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{
		"host":     conn.Host,
		"port":     conn.Port,
		"database": conn.Database,
		"username": conn.Username,
		"password": conn.Password,
		"tls":      conn.Tls,
		"sslCa":    conn.SslCa,
		"sslCert":  conn.SslCert,
		"sslKey":   conn.SslKey,
	})
	if err != nil {
		return resolveFailure(ExternalMysqlCheck, err)
	}
	if v["host"] == "" {
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeFail, Message: "host is required"}
	}
	if v["port"] == "" {
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeFail, Message: "port is required"}
	}
	if v["database"] == "" {
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeFail, Message: "database is required"}
	}

	cfg := mysql.NewConfig()
	cfg.Net = preflightMysqlNetwork
	cfg.Addr = net.JoinHostPort(v["host"], v["port"])
	cfg.User = v["username"]
	cfg.Passwd = v["password"]
	// The operator doesn't create external databases, so the app needs this one to already exist.
	cfg.DBName = v["database"]
	cfg.Timeout = externalMysqlTimeout
	// Same tls values the operator publishes in the application's DSN, so the check negotiates like the app.
	cfg.TLSConfig = v["tls"]
	tlsCfg, err := mysqlTLSConfig(v["host"], v["tls"], v["sslCa"], v["sslCert"], v["sslKey"])
	if err != nil {
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeFail, Message: err.Error()}
	}
	if tlsCfg != nil {
		cfg.TLS = tlsCfg
		cfg.AllowFallbackToPlaintext = v["tls"] == "preferred"
	}

	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeUnknown, Message: redact(err.Error(), v["password"])}
	}

	db := sql.OpenDB(connector)
	defer db.Close()

	ctx, cancel := context.WithTimeout(ctx, externalMysqlTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		// A server error packet (1045 access denied, 1049 unknown database, ...) means MySQL was reached and refused
		// us. A TLS failure (wrong sslCa, untrusted cert) is a handshake failure the in-cluster TCP probe can't cover.
		kind := connectFailureKind(err)
		var myErr *mysql.MySQLError
		if errors.As(err, &myErr) {
			kind = FailureRejected
		}
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeFail, Failure: kind,
			Message: fmt.Sprintf("cannot connect to %s: %s", cfg.Addr, redact(err.Error(), v["password"]))}
	}

	metadata, err := readExternalMysqlMetadata(ctx, db)
	if err != nil {
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeUnknown,
			Message: fmt.Sprintf("connected to %s but could not inspect MySQL requirements: %s", cfg.Addr, redact(err.Error(), v["password"]))}
	}
	return evaluateExternalMysqlMetadata(metadata, v["database"])
}

func readExternalMysqlMetadata(ctx context.Context, db *sql.DB) (externalMysqlMetadata, error) {
	// CURRENT_ROLE() is session-scoped. Pin all metadata and grant queries to one connection so
	// SHOW GRANTS expands the roles that are active for the same authenticated session.
	conn, err := db.Conn(ctx)
	if err != nil {
		return externalMysqlMetadata{}, fmt.Errorf("reserve connection for metadata queries: %w", err)
	}
	defer conn.Close()

	var metadata externalMysqlMetadata
	err = conn.QueryRowContext(ctx, `SELECT VERSION(), @@character_set_server, @@collation_server, @@character_set_database, @@collation_database`).Scan(
		&metadata.version,
		&metadata.serverCharset,
		&metadata.serverCollation,
		&metadata.databaseCharset,
		&metadata.databaseCollation,
	)
	if err != nil {
		return externalMysqlMetadata{}, fmt.Errorf("query version and charset/collation: %w", err)
	}
	var variable, partialRevokes string
	err = conn.QueryRowContext(ctx, "SHOW VARIABLES LIKE 'partial_revokes'").Scan(&variable, &partialRevokes)
	if err == nil {
		metadata.partialRevokes = strings.EqualFold(partialRevokes, "ON") || partialRevokes == "1"
	} else if !errors.Is(err, sql.ErrNoRows) {
		return externalMysqlMetadata{}, fmt.Errorf("query partial_revokes: %w", err)
	}

	activeRoles := ""
	version, versionErr := parseMysqlVersion(metadata.version)
	// MySQL 5.7 does not support roles. Preserve its deterministic minimum-version failure rather
	// than replacing it with an unknown result from a CURRENT_ROLE() syntax error.
	if versionErr == nil && version.Major() >= 8 && !strings.Contains(strings.ToLower(metadata.version), "mariadb") {
		if err := conn.QueryRowContext(ctx, "SELECT CURRENT_ROLE()").Scan(&activeRoles); err != nil {
			return externalMysqlMetadata{}, fmt.Errorf("query active roles: %w", err)
		}
	}

	rows, err := conn.QueryContext(ctx, mysqlGrantQuery(activeRoles))
	if err != nil {
		return externalMysqlMetadata{}, fmt.Errorf("query grants: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var grant string
		if err := rows.Scan(&grant); err != nil {
			return externalMysqlMetadata{}, fmt.Errorf("read grants: %w", err)
		}
		metadata.grants = append(metadata.grants, grant)
	}
	if err := rows.Err(); err != nil {
		return externalMysqlMetadata{}, fmt.Errorf("read grants: %w", err)
	}
	return metadata, nil
}

func mysqlGrantQuery(activeRoles string) string {
	query := "SHOW GRANTS FOR CURRENT_USER()"
	activeRoles = strings.TrimSpace(activeRoles)
	if activeRoles == "" || strings.EqualFold(activeRoles, "NONE") {
		return query
	}
	return query + " USING " + activeRoles
}

func evaluateExternalMysqlMetadata(metadata externalMysqlMetadata, database string) Result {
	version, err := parseMysqlVersion(metadata.version)
	if err != nil {
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeUnknown, Message: err.Error()}
	}

	var blockers []string
	if strings.Contains(strings.ToLower(metadata.version), "mariadb") {
		blockers = append(blockers, fmt.Sprintf("server %q is MariaDB; W&B requires MySQL %s or newer", metadata.version, minimumExternalMysqlVersion))
	} else if version.LessThan(mysqlMinimumVersion) {
		blockers = append(blockers, fmt.Sprintf("MySQL %s is below the required minimum %s", version, minimumExternalMysqlVersion))
	}
	if missing := missingMysqlMigrationPrivileges(metadata.grants, database, metadata.partialRevokes); len(missing) > 0 {
		blockers = append(blockers, fmt.Sprintf("missing migration privileges on database %q: %s", database, strings.Join(missing, ", ")))
	}
	if len(blockers) > 0 {
		return Result{Check: ExternalMysqlCheck, Outcome: OutcomeFail, Message: strings.Join(blockers, "; ")}
	}

	message := fmt.Sprintf(
		"MySQL %s; migration privileges verified; database charset/collation %s/%s; server defaults %s/%s",
		version,
		metadata.databaseCharset,
		metadata.databaseCollation,
		metadata.serverCharset,
		metadata.serverCollation,
	)
	if !strings.EqualFold(metadata.databaseCharset, expectedMysqlCharset) ||
		!strings.EqualFold(metadata.databaseCollation, expectedMysqlCollation) {
		message += fmt.Sprintf(
			"; warning: W&B expects database charset/collation %s/%s",
			expectedMysqlCharset,
			expectedMysqlCollation,
		)
	}
	return Result{Check: ExternalMysqlCheck, Outcome: OutcomePass, Message: message}
}

func parseMysqlVersion(raw string) (*semver.Version, error) {
	prefix := mysqlVersionPrefix.FindString(raw)
	if prefix == "" {
		return nil, fmt.Errorf("cannot parse MySQL version %q", raw)
	}
	version, err := semver.NewVersion(strings.TrimSpace(prefix))
	if err != nil {
		return nil, fmt.Errorf("cannot parse MySQL version %q: %w", raw, err)
	}
	return version, nil
}

func missingMysqlMigrationPrivileges(grants []string, database string, partialRevokes bool) []string {
	granted := make(map[string]bool, len(mysqlMigrationPrivileges))
	revoked := make(map[string]bool, len(mysqlMigrationPrivileges))
	databaseGrantSelected := false
	for _, statement := range grants {
		privileges, scope, isRevoke, ok := parseMysqlPrivilegeStatement(statement)
		if !ok || !mysqlGrantScopeCoversDatabase(scope, database, partialRevokes) {
			continue
		}
		// Global privileges are additive. At database scope, MySQL uses only the first matching grant,
		// so combining later wildcard matches could report privileges the account does not have.
		if !isRevoke && scope != "*.*" {
			if databaseGrantSelected {
				continue
			}
			databaseGrantSelected = true
		}
		target := granted
		if isRevoke {
			target = revoked
		}
		if privileges == "ALL" || privileges == "ALL PRIVILEGES" {
			for _, privilege := range mysqlMigrationPrivileges {
				target[privilege] = true
			}
			continue
		}
		for _, privilege := range strings.Split(privileges, ",") {
			target[strings.ToUpper(strings.TrimSpace(privilege))] = true
		}
	}
	for privilege := range revoked {
		delete(granted, privilege)
	}

	var missing []string
	for _, privilege := range mysqlMigrationPrivileges {
		if !granted[privilege] {
			missing = append(missing, privilege)
		}
	}
	sort.Strings(missing)
	return missing
}

func parseMysqlPrivilegeStatement(statement string) (privileges string, scope string, isRevoke bool, ok bool) {
	upper := strings.ToUpper(statement)
	prefix, suffix := "GRANT ", " TO "
	if strings.HasPrefix(upper, "REVOKE ") {
		prefix, suffix, isRevoke = "REVOKE ", " FROM ", true
	} else if !strings.HasPrefix(upper, prefix) {
		return "", "", false, false
	}
	on := strings.Index(upper, " ON ")
	if on < 0 {
		return "", "", false, false
	}
	end := strings.Index(upper[on+4:], suffix)
	if end < 0 {
		return "", "", false, false
	}
	end += on + 4
	return strings.TrimSpace(upper[len(prefix):on]), strings.TrimSpace(statement[on+4 : end]), isRevoke, true
}

func mysqlGrantScopeCoversDatabase(scope, database string, partialRevokes bool) bool {
	if scope == "*.*" {
		return true
	}
	if !strings.HasSuffix(scope, ".*") {
		return false
	}
	schema := strings.TrimSuffix(scope, ".*")
	if len(schema) >= 2 && schema[0] == '`' && schema[len(schema)-1] == '`' {
		schema = strings.ReplaceAll(schema[1:len(schema)-1], "``", "`")
	}
	var pattern strings.Builder
	pattern.WriteString("(?s)^")
	escaped := false
	for _, char := range schema {
		if escaped {
			pattern.WriteString(regexp.QuoteMeta(string(char)))
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if !partialRevokes && char == '%' {
			pattern.WriteString(".*")
		} else if !partialRevokes && char == '_' {
			pattern.WriteString(".")
		} else {
			pattern.WriteString(regexp.QuoteMeta(string(char)))
		}
	}
	if escaped {
		pattern.WriteString(`\\`)
	}
	pattern.WriteString("$")
	return regexp.MustCompile(pattern.String()).MatchString(database)
}

// mysqlTLSConfig returns nil when no certificate material is set, leaving the tls mode to the driver.
func mysqlTLSConfig(host, mode, ca, cert, key string) (*tls.Config, error) {
	if mode == "false" || (ca == "" && cert == "" && key == "") {
		return nil, nil
	}
	cfg := &tls.Config{
		ServerName: host,
		// Only when the user chose skip-verify/preferred, matching the driver's handling of those modes.
		InsecureSkipVerify: mode == "skip-verify" || mode == "preferred",
	}
	if ca != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(ca)) {
			return nil, errors.New("sslCa is not valid PEM")
		}
		cfg.RootCAs = pool
	}
	if cert != "" || key != "" {
		pair, err := tls.X509KeyPair([]byte(cert), []byte(key))
		if err != nil {
			return nil, errors.New("invalid sslCert/sslKey")
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}

// redact removes resolved Secret values from messages that can land in status or logs.
func redact(msg string, secrets ...string) string {
	unique := make(map[string]struct{}, len(secrets))
	redactions := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if _, seen := unique[secret]; seen {
			continue
		}
		unique[secret] = struct{}{}
		redactions = append(redactions, secret)
	}
	// Replace the most specific values first. Otherwise replacing a shorter
	// component can prevent an overlapping full secret from matching, leaving
	// the remainder visible in status and logs.
	sort.SliceStable(redactions, func(i, j int) bool {
		return len(redactions[i]) > len(redactions[j])
	})
	pairs := make([]string, 0, len(redactions)*2)
	for _, secret := range redactions {
		pairs = append(pairs, secret, "***")
	}
	if len(pairs) == 0 {
		return msg
	}
	return strings.NewReplacer(pairs...).Replace(msg)
}
