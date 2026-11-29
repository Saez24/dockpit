package dockeredit

import "fmt"

// StackLabels identifies a service in a checked stack plan.
type StackLabels struct {
	Stack      string
	Service    string
	ConfigHash string
}

// BuildStack builds the create body for a checked stack service. System
// labels are derived from the plan and may never come from the service spec.
func BuildStack(spec *EditSpec, jobID string, netIDs map[string]string, sys StackLabels) (*CreateBody, error) {
	if spec == nil || !ValidStackName(sys.Stack) || !reStackService.MatchString(sys.Service) || !reHex64.MatchString(sys.ConfigHash) {
		return nil, fmt.Errorf("%w: invalid stack service plan", ErrBuild)
	}
	for key := range spec.Labels {
		if reservedLabelKey(key) {
			return nil, fmt.Errorf("%w: reserved stack label", ErrBuild)
		}
	}
	body, err := Build(spec, jobID, netIDs)
	if err != nil {
		return nil, err
	}
	dir := "/var/lib/dockpit-helper/stacks/" + sys.Stack
	body.Labels[composeProjectLabel] = sys.Stack
	body.Labels[composeServiceLabel] = sys.Service
	body.Labels[composeHashLabel] = sys.ConfigHash
	body.Labels["com.docker.compose.container-number"] = "1"
	body.Labels["com.docker.compose.oneoff"] = "False"
	body.Labels["com.docker.compose.project.working_dir"] = dir
	body.Labels["com.docker.compose.project.config_files"] = dir + "/deployed.yaml"
	body.Labels[dockpitStackLabel] = sys.Stack
	return body, nil
}
