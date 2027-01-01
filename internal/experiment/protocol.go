package experiment

// Protocol describes a measurement for human review. It cannot authorize
// execution, change a workflow, or claim a predicted improvement.
type Protocol struct {
	Probe        string   `json:"probe"`
	Endpoint     string   `json:"endpoint"`
	Intervention string   `json:"intervention"`
	Control      string   `json:"control"`
	Preserve     []string `json:"preserve"`
	Stop         []string `json:"stop"`
}

func Design(probe string) (Protocol, bool) {
	p := Protocol{Probe: probe,
		Control:  "Use the same tree, event, toolchain, runner image, capacity and cache temperature. Randomize baseline and candidate order within independent changes.",
		Preserve: []string{"Test identities, variants and exit propagation", "Coverage thresholds, required checks and negative controls", "Artifact paths, contents and side effects"},
		Stop:     []string{"Any lost output, test or expected failure", "New failure, interference, loss of access or budget overrun"},
	}
	switch probe {
	case "steps":
		p.Endpoint = "Observed seconds of the dominant step"
		p.Intervention = "Instrument only that step. Compare instrumented and original jobs to quantify measurement overhead before changing their work."
	case "gate":
		p.Endpoint = "Seconds until the last confirmed required check"
		p.Intervention = "Confirm the check producer, then compare scheduling the selected independent job first with its current scheduling. Keep all dependencies intact."
	case "context":
		p.Endpoint = "Total runner seconds per matched workload"
		p.Intervention = "Compare the current run with a repeat on a fixed runner image. Record image and workload variation before proposing any change."
	case "failure":
		p.Endpoint = "Failure frequency for a fixed test identity"
		p.Intervention = "Compare identical revisions with and without an isolated dependency cache. Retain failed attempts and retries."
	default:
		return Protocol{}, false
	}
	return p, true
}
