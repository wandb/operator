package preflight

import (
	"strings"
	"testing"
)

func TestEvaluateExternalMysqlMetadata(t *testing.T) {
	valid := externalMysqlMetadata{
		version:           "8.0.40-log",
		serverCharset:     "utf8mb4",
		serverCollation:   "utf8mb4_0900_ai_ci",
		databaseCharset:   expectedMysqlCharset,
		databaseCollation: expectedMysqlCollation,
		grants:            []string{"GRANT ALL PRIVILEGES ON `wandb`.* TO `wandb`@`%`"},
	}

	tests := []struct {
		name     string
		metadata externalMysqlMetadata
		want     Outcome
		contains string
	}{
		{name: "supported MySQL with schema grants", metadata: valid, want: OutcomePass, contains: "migration privileges verified"},
		{name: "old MySQL", metadata: withMysqlVersion(valid, "5.7.44-log"), want: OutcomeFail, contains: "below the required minimum 8.0.0"},
		{name: "MariaDB is not MySQL", metadata: withMysqlVersion(valid, "10.11.6-MariaDB"), want: OutcomeFail, contains: "is MariaDB"},
		{name: "unparseable version", metadata: withMysqlVersion(valid, "unknown"), want: OutcomeUnknown, contains: "cannot parse MySQL version"},
		{name: "missing migration grants", metadata: withMysqlGrants(valid, "GRANT SELECT, INSERT ON `wandb`.* TO `wandb`@`%`"), want: OutcomeFail, contains: "missing migration privileges"},
		{name: "grants on another database do not count", metadata: withMysqlGrants(valid, "GRANT ALL PRIVILEGES ON `other`.* TO `wandb`@`%`"), want: OutcomeFail, contains: "missing migration privileges"},
		{name: "charset mismatch is advisory", metadata: withMysqlDatabaseEncoding(valid, "latin1", "latin1_swedish_ci"), want: OutcomePass, contains: "warning: W&B expects database charset/collation utf8mb4/utf8mb4_general_ci"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := evaluateExternalMysqlMetadata(tt.metadata, "wandb")
			if got.Outcome != tt.want {
				t.Fatalf("Outcome = %q (%s), want %q", got.Outcome, got.Message, tt.want)
			}
			if !strings.Contains(got.Message, tt.contains) {
				t.Errorf("Message = %q, want it to contain %q", got.Message, tt.contains)
			}
		})
	}
}

func TestMissingMysqlMigrationPrivileges(t *testing.T) {
	allRequired := "GRANT ALTER, CREATE, DELETE, DROP, INDEX, INSERT, REFERENCES, SELECT, UPDATE ON `wandb`.* TO `wandb`@`%`"
	if missing := missingMysqlMigrationPrivileges([]string{allRequired}, "wandb"); len(missing) != 0 {
		t.Fatalf("missingMysqlMigrationPrivileges() = %v, want none", missing)
	}

	global := "GRANT ALL PRIVILEGES ON *.* TO `wandb`@`%`"
	if missing := missingMysqlMigrationPrivileges([]string{global}, "wandb"); len(missing) != 0 {
		t.Fatalf("global ALL PRIVILEGES left missing privileges: %v", missing)
	}

	escaped := "GRANT ALL PRIVILEGES ON `wan``db`.* TO `wandb`@`%`"
	if missing := missingMysqlMigrationPrivileges([]string{escaped}, "wan`db"); len(missing) != 0 {
		t.Fatalf("escaped database grant left missing privileges: %v", missing)
	}
}

func TestMysqlGrantQuery(t *testing.T) {
	tests := []struct {
		name        string
		activeRoles string
		want        string
	}{
		{name: "no active roles", activeRoles: "NONE", want: "SHOW GRANTS FOR CURRENT_USER()"},
		{name: "empty role response", activeRoles: "", want: "SHOW GRANTS FOR CURRENT_USER()"},
		{name: "one active role", activeRoles: "`wandb_migrator`@`%`", want: "SHOW GRANTS FOR CURRENT_USER() USING `wandb_migrator`@`%`"},
		{name: "multiple active roles", activeRoles: "`wandb_reader`@`%`,`wandb_writer`@`%`", want: "SHOW GRANTS FOR CURRENT_USER() USING `wandb_reader`@`%`,`wandb_writer`@`%`"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mysqlGrantQuery(tt.activeRoles); got != tt.want {
				t.Errorf("mysqlGrantQuery(%q) = %q, want %q", tt.activeRoles, got, tt.want)
			}
		})
	}
}

func withMysqlVersion(metadata externalMysqlMetadata, version string) externalMysqlMetadata {
	metadata.version = version
	return metadata
}

func withMysqlGrants(metadata externalMysqlMetadata, grants ...string) externalMysqlMetadata {
	metadata.grants = grants
	return metadata
}

func withMysqlDatabaseEncoding(metadata externalMysqlMetadata, charset, collation string) externalMysqlMetadata {
	metadata.databaseCharset = charset
	metadata.databaseCollation = collation
	return metadata
}
