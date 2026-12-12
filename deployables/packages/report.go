package packages

// Report records the plan for the source version, including entries that could
// not be analyzed. Deployables and Problems follow declaration and check order.
type Report struct {
	Manifest      *Manifest          `json:"manifest,omitempty"`
	Name          string             `json:"name,omitempty"`
	FormatVersion int                `json:"formatVersion,omitempty"`
	SourceVersion string             `json:"sourceVersion,omitempty"`
	Deployables   []DeployableReport `json:"deployables"`
	Problems      []Problem          `json:"problems"`
	OK            bool               `json:"ok"`
}

// DeployableReport carries the declared deployment settings and resolved build plan.
type DeployableReport struct {
	DisplayName    string              `json:"displayName,omitempty"`
	Deployment     *ManifestDeployment `json:"deployment,omitempty"`
	Name           string              `json:"name"`
	Kind           string              `json:"kind"`
	Path           string              `json:"path"`
	Assets         []ManifestAsset     `json:"assets,omitempty"`
	BuildPlan      string              `json:"buildPlan"`
	Command        string              `json:"command,omitempty"`
	Output         string              `json:"output"`
	Prebuilt       bool                `json:"prebuilt"`
	Binding        *ManifestBinding    `json:"binding,omitempty"`
	Testing        *ManifestTesting    `json:"testing,omitempty"`
	ResolutionTail string              `json:"resolutionTail,omitempty"`
	Problem        *Problem            `json:"problem,omitempty"`
}

type Problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Scope   string `json:"scope,omitempty"`
	Fatal   bool   `json:"fatal"`
}

func (rep *Report) recordRefusal(refusal *Refusal) *Problem {
	problem := Problem{Code: refusal.Code, Message: refusal.Detail, Scope: refusal.Scope, Fatal: true}
	rep.Problems = append(rep.Problems, problem)
	rep.OK = false
	return &problem
}

// FirstFatal returns the refusal the deployment records when more than one check fails.
func (rep *Report) FirstFatal() *Problem {
	for i := range rep.Problems {
		if rep.Problems[i].Fatal {
			return &rep.Problems[i]
		}
	}
	return nil
}
