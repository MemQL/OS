package packages

import (
	"fmt"
	"io/fs"
	"path"
)

type Options struct {
	// SourceVersion identifies the snapshot supplied by the caller.
	SourceVersion string
	// Limits bounds the declared assets. Unset limits take their defaults.
	Limits Limits
}

// Analyze reads a repository snapshot and describes what each declared
// deployable would build. It returns the report even on refusal, along with
// the first fatal error. Source fetching and building happen separately.
func Analyze(tree fs.FS, opts Options) (*Report, error) {
	report := &Report{
		SourceVersion: opts.SourceVersion,
		OK:            true,
		Deployables:   []DeployableReport{},
		Problems:      []Problem{},
	}
	manifest, err := ReadManifest(tree)
	if err != nil {
		report.recordRefusal(err.(*Refusal))
		return report, err
	}
	report.Manifest = manifest
	report.Name = manifest.Name
	report.FormatVersion = manifest.FormatVersion

	for _, deployable := range manifest.Deployables {
		report.Deployables = append(report.Deployables, analyzeDeployable(tree, deployable, report))
	}
	for i := range report.Deployables {
		entry := &report.Deployables[i]
		if err := assetDeclaredLimits(entry.Assets, opts.Limits); err != nil {
			entry.Problem = report.recordRefusal(refuseScoped(CodeSourceTooLarge, entry.Name, "%v", err))
		}
		switch count := len(entry.Assets); {
		case count == 1:
			entry.BuildPlan += "; imports 1 external asset after build"
		case count > 1:
			entry.BuildPlan += fmt.Sprintf("; imports %d external assets after build", count)
		}
	}
	if problem := report.FirstFatal(); problem != nil {
		return report, &Refusal{Code: problem.Code, Detail: problem.Message, Scope: problem.Scope}
	}
	return report, nil
}

func analyzeDeployable(tree fs.FS, declared ManifestDeployable, report *Report) DeployableReport {
	command, output := declared.BuildPlanFor()
	entry := DeployableReport{
		Name:           declared.Name,
		DisplayName:    declared.DisplayName,
		Deployment:     declared.Deployment,
		Kind:           declared.Kind,
		Path:           declared.Path,
		Command:        command,
		Output:         output,
		Binding:        declared.Binding,
		Testing:        declared.Testing,
		ResolutionTail: declared.ResolutionTail,
		Assets:         declared.Assets,
	}
	// Keep the kind refusal first so an unsupported kind has the same
	// diagnosis whether or not its declared directory is present.
	if !ValidKind(entry.Kind) {
		entry.Problem = report.recordRefusal(refuseScoped(CodeDeployableKindUnknown, entry.Name,
			"deployable %q declares kind %q. This cluster serves %s, %s and %s.",
			entry.Name, entry.Kind, KindSPA, KindStatic, KindStorefront))
	} else if !isDirIn(tree, entry.Path) {
		entry.Problem = report.recordRefusal(refuseScoped(CodeDeployablePathMissing, entry.Name,
			"deployable %q points at %q, which is not a directory in this source.", entry.Name, entry.Path))
	}
	switch {
	case entry.Problem != nil:
		entry.BuildPlan = "not analyzed -- see the problem on this deployable"
	case hasFileIn(tree, path.Join(entry.Path, output, "index.html")):
		entry.Prebuilt = true
		entry.BuildPlan = "prebuilt output found -- build skipped"
	default:
		entry.BuildPlan = command + " (output: " + output + ")"
	}
	return entry
}

func isDirIn(tree fs.FS, name string) bool {
	clean := path.Clean(name)
	if name == "" || !fs.ValidPath(clean) {
		return false
	}
	info, err := fs.Stat(tree, clean)
	return err == nil && info.IsDir()
}

func hasFileIn(tree fs.FS, name string) bool {
	clean := path.Clean(name)
	if !fs.ValidPath(clean) {
		return false
	}
	info, err := fs.Stat(tree, clean)
	return err == nil && !info.IsDir()
}
