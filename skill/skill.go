// Package skill holds the template of the SKILL.md that ghm skill export
// prints.
package skill

import _ "embed"

//go:embed SKILL.md.tmpl
var Template string
