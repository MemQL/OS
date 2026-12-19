package measure

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

func summarize(kind string, cases []Case, calls []Call) KindSums {
	s := KindSums{Kind: kind, Cases: len(cases)}
	var cold, warm []Call
	for _, c := range cases {
		seen, ok, asked, did := false, true, false, true
		for _, v := range calls {
			if v.Case != c.ID {
				continue
			}
			seen = true
			ok = ok && v.Passed
			asked = asked || v.Asked
			did = did && v.Did
			if v.Cold {
				cold = append(cold, v)
			} else {
				warm = append(warm, v)
			}
		}
		if seen && ok {
			s.CasesPassed++
		}
		if asked {
			s.Asked++
			if did {
				s.Did++
			}
		}
	}
	s.Cold = timings(cold)
	s.Warm = timings(warm)
	return s
}
func timings(calls []Call) Times {
	if len(calls) == 0 {
		return Times{}
	}
	var total, load, prompt, out, inT, outT, speed []float64
	for _, c := range calls {
		total = append(total, c.Seconds)
		load = append(load, c.LoadSeconds)
		prompt = append(prompt, c.PromptSeconds)
		out = append(out, c.OutputSeconds)
		inT = append(inT, float64(c.TokensIn))
		outT = append(outT, float64(c.TokensOut))
		speed = append(speed, c.TokensPerSecond)
	}
	return Times{Calls: len(calls), Seconds: middle(total), FastestSeconds: slices.Min(total), SlowestSeconds: slices.Max(total), LoadSeconds: middle(load), PromptSeconds: middle(prompt), OutputSeconds: middle(out), TokensIn: middle(inT), TokensOut: middle(outT), TokensPerSecond: middle(speed)}
}
func WriteText(w io.Writer, r Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s %s\n", r.Model.Name, r.Model.Parameters, r.Model.Quantization)
	for _, s := range r.Kinds {
		fmt.Fprintf(&b, "%s passed %d of %d, preferred %d of %d, cold %.2fs, warm %.2fs, %.1f tokens/s warm\n", s.Kind, s.CasesPassed, s.Cases, s.Did, s.Asked, s.Cold.Seconds, s.Warm.Seconds, s.Warm.TokensPerSecond)
	}
	for _, c := range r.Calls {
		if !c.Passed {
			why := c.Error
			if why == "" {
				why = c.SchemaProblem
			}
			if len(c.Problems) > 0 {
				why = c.Problems[0].Says
			}
			fmt.Fprintf(&b, "%s pass %d failed — %s\n", c.Case, c.Pass, why)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
