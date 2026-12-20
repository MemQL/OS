// Package pipelines holds the wire types of the optional pipeline manifest block.
// Deployables checks its shape and leaves execution semantics to Pipelines.
package pipelines

type Spec struct {
	Inputs     []string           `yaml:"inputs,omitempty" json:"inputs,omitempty"`
	Schedule   string             `yaml:"schedule,omitempty" json:"schedule,omitempty"`
	Workflow   string             `yaml:"workflow,omitempty" json:"workflow,omitempty"`
	Platform   string             `yaml:"platform,omitempty" json:"platform,omitempty"`
	Image      string             `yaml:"image,omitempty" json:"image,omitempty"`
	Services   map[string]Service `yaml:"services,omitempty" json:"services,omitempty"`
	Repeatable bool               `yaml:"repeatable,omitempty" json:"repeatable,omitempty"`
	Caches     []string           `yaml:"caches,omitempty" json:"caches,omitempty"`
	Select     *Select            `yaml:"select,omitempty" json:"select,omitempty"`
	Stages     []StageSpec        `yaml:"stages" json:"stages"`
}

type Select struct {
	Go         string              `yaml:"go,omitempty" json:"go,omitempty"`
	DBGated    []string            `yaml:"dbGated,omitempty" json:"dbGated,omitempty"`
	Full       []string            `yaml:"full,omitempty" json:"full,omitempty"`
	TestInputs []string            `yaml:"testInputs,omitempty" json:"testInputs,omitempty"`
	Buckets    map[string][]string `yaml:"buckets,omitempty" json:"buckets,omitempty"`
}

type StageSpec struct {
	Security        bool       `yaml:"security,omitempty" json:"security,omitempty"`
	Schedule        string     `yaml:"schedule,omitempty" json:"schedule,omitempty"`
	RunAfterFailure bool       `yaml:"runAfterFailure,omitempty" json:"runAfterFailure,omitempty"`
	Name            string     `yaml:"name" json:"name"`
	Needs           []string   `yaml:"needs,omitempty" json:"needs,omitempty"`
	On              []string   `yaml:"on,omitempty" json:"on,omitempty"`
	Channel         string     `yaml:"channel,omitempty" json:"channel,omitempty"`
	Links           []Link     `yaml:"links,omitempty" json:"links,omitempty"`
	Steps           []StepSpec `yaml:"steps,omitempty" json:"steps,omitempty"`
}

type StepSpec struct {
	Verification     bool              `yaml:"verification,omitempty" json:"verification,omitempty"`
	Repeatable       *bool             `yaml:"repeatable,omitempty" json:"repeatable,omitempty"`
	GitHubReadToken  bool              `yaml:"githubReadToken,omitempty" json:"githubReadToken,omitempty"`
	CheckoutHistory  string            `yaml:"checkoutHistory,omitempty" json:"checkoutHistory,omitempty"`
	RepositoryChange *RepositoryChange `yaml:"repositoryChange,omitempty" json:"repositoryChange,omitempty"`
	SARIF            *SARIFReport      `yaml:"sarif,omitempty" json:"sarif,omitempty"`
	CPUMilli         int               `yaml:"cpuMilli,omitempty" json:"cpuMilli,omitempty"`

	ImageBuild      *ImageBuild     `yaml:"imageBuild,omitempty" json:"imageBuild,omitempty"`
	MemoryMiB       int             `yaml:"memoryMiB,omitempty" json:"memoryMiB,omitempty"`
	Image           string          `yaml:"image,omitempty" json:"image,omitempty"`
	Placement       string          `yaml:"placement,omitempty" json:"placement,omitempty"`
	Execution       string          `yaml:"execution,omitempty" json:"execution,omitempty"`
	Platform        string          `yaml:"platform,omitempty" json:"platform,omitempty"`
	Name            string          `yaml:"name" json:"name"`
	Run             string          `yaml:"run,omitempty" json:"run,omitempty"`
	Packages        string          `yaml:"packages,omitempty" json:"packages,omitempty"`
	PackageRoots    []string        `yaml:"packageRoots,omitempty" json:"packageRoots,omitempty"`
	Only            string          `yaml:"only,omitempty" json:"only,omitempty"`
	Shards          int             `yaml:"shards,omitempty" json:"shards,omitempty"`
	When            *When           `yaml:"when,omitempty" json:"when,omitempty"`
	Needs           map[string]bool `yaml:"needs,omitempty" json:"needs,omitempty"`
	Services        []string        `yaml:"services,omitempty" json:"services,omitempty"`
	Caches          *[]string       `yaml:"caches,omitempty" json:"caches,omitempty"`
	Timeout         string          `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Artifacts       []string        `yaml:"artifacts,omitempty" json:"artifacts,omitempty"`
	Secrets         []string        `yaml:"secrets,omitempty" json:"secrets,omitempty"`
	ImagePullSecret string          `yaml:"imagePullSecret,omitempty" json:"imagePullSecret,omitempty"`
}

type When struct {
	Bucket string `yaml:"bucket" json:"bucket"`
}

type SARIFReport struct {
	Destination string `yaml:"destination,omitempty" json:"destination,omitempty"`
	Step        string `yaml:"step" json:"step"`
	Path        string `yaml:"path" json:"path"`
}

type Link struct {
	Label string `json:"label" yaml:"label"`
	URL   string `json:"url" yaml:"url"`
}

type Service struct {
	Image string            `json:"image" yaml:"image"`
	Env   map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	Ready string            `json:"ready,omitempty" yaml:"ready,omitempty"`
}

type ImageBuild struct {
	Context    string            `yaml:"context" json:"context"`
	Dockerfile string            `yaml:"dockerfile" json:"dockerfile"`
	Target     string            `yaml:"target,omitempty" json:"target,omitempty"`
	Args       map[string]string `yaml:"args,omitempty" json:"args,omitempty"`
}

type RepositoryChange struct {
	Rule string `yaml:"rule" json:"rule"`
	Step string `yaml:"step" json:"step"`
	Path string `yaml:"path" json:"path"`
}
