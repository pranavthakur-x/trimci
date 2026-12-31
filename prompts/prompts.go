// Package prompts embeds review instructions so binaries need no runtime files.
package prompts

import _ "embed"

//go:embed finding.md
var Finding string

//go:embed explain.md
var Explain string

//go:embed chat.md
var Chat string

//go:embed review.md
var Review string

//go:embed review-output.md
var ReviewOutput string

//go:embed investigate.md
var Investigate string

//go:embed investigate-output.md
var InvestigateOutput string
