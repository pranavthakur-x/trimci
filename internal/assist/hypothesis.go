package assist

import "github.com/trimci/trimci/internal/investigation/evidence"

// StepTest compares one numbered step across different run IDs. Repeated
// attempts and matrix legs are not independent observations.
type StepTest struct {
	Number  int `json:"step"`
	Support int `json:"supporting_runs"`
	Against int `json:"contradicting_runs"`
	Unknown int `json:"unresolved_runs"`
}

func stepTest(target evidence.JobRow, rows []evidence.JobRow) *StepTest {
	if target.Cohort == "" || target.Seconds == nil || target.Run == "" {
		return nil
	}
	var number int
	for _, s := range target.Steps {
		if s.Number > 0 && s.Seconds > *target.Seconds/2 && s.Seconds <= *target.Seconds {
			if number != 0 {
				return nil
			}
			number = s.Number
		}
	}
	if number == 0 {
		return nil
	}
	result := &StepTest{Number: number}
	byRun := map[string]int{}
	for _, job := range rows {
		if job.Cohort != target.Cohort || job.Run == "" || job.Class != evidence.Observed || job.Result != target.Result || job.Seconds == nil {
			continue
		}
		if _, seen := byRun[job.Run]; seen {
			byRun[job.Run] = 0
			continue
		}
		byRun[job.Run] = 0
		var total int64
		seen := map[int]bool{}
		for _, s := range job.Steps {
			if s.Number <= 0 || s.Seconds <= 0 || seen[s.Number] || s.Seconds > *job.Seconds-total {
				byRun[job.Run] = 0
				break
			}
			total += s.Seconds
			seen[s.Number] = true
			if s.Number == number {
				byRun[job.Run] = -1
				if s.Seconds > *job.Seconds/2 {
					byRun[job.Run] = 1
				}
			}
		}
	}
	if byRun[target.Run] != 1 {
		return nil
	}
	for _, vote := range byRun {
		switch vote {
		case 1:
			result.Support++
		case -1:
			result.Against++
		default:
			result.Unknown++
		}
	}
	if result.Support < 2 || result.Support <= result.Against+result.Unknown {
		return nil
	}
	return result
}
