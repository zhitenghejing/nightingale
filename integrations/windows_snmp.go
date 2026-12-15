package integrations

import "embed"

// WindowsSNMP is shared by the native integration and the independent host catalog release.
//
//go:embed Windows_SNMP/markdown/README.md Windows_SNMP/metrics/categraf.json Windows_SNMP/dashboards/overview.json Windows_SNMP/alerts/default.json
var WindowsSNMP embed.FS
