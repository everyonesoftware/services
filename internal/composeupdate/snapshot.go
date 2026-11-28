package composeupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"services/internal/groups"
)

// composeSnapshot is private execution input, never persisted or logged. Compose
// config emits an interpolated model with dollar signs escaped for reloading.
type composeSnapshot = map[string]json.RawMessage

var fullImageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type privateInputRunner interface {
	RunInput(context.Context, string, []string, []byte) error
}

func readComposeSnapshot(ctx context.Context, runner Runner, dir string, args []string) (composeSnapshot, error) {
	output, ok := runner.(privateOutputRunner)
	if !ok {
		return nil, errors.New("private Compose config reader is not configured")
	}
	data, err := output.Output(ctx, dir, append(slices.Clone(args), "config", "--format", "json"))
	if err != nil {
		return nil, errors.New("resolve Compose config failed")
	}
	// Compact JSON removes formatting differences without logging or dropping
	// fields outside the planner's typed, scope-specific projection.
	var compact bytes.Buffer
	var snapshot composeSnapshot
	if json.Compact(&compact, data) != nil || json.Unmarshal(compact.Bytes(), &snapshot) != nil || len(snapshot) == 0 {
		return nil, errors.New("invalid resolved Compose config")
	}
	return snapshot, nil
}

func pinnedSnapshot(snapshot composeSnapshot, member groups.Container, image string) ([]byte, error) {
	if !fullImageID.MatchString(image) {
		return nil, errors.New("selected image has no full immutable ID")
	}
	var services map[string]composeSnapshot
	if json.Unmarshal(snapshot["services"], &services) != nil || services[member.Service] == nil {
		return nil, errors.New("selected service is missing from resolved Compose config")
	}
	service := services[member.Service]
	// These are resolved from the project environment at container creation,
	// not serialised as values by Compose config. Do not re-resolve them or
	// start a partially configured container with the empty snapshot env-file.
	for _, kind := range []string{"configs", "secrets"} {
		var sources []struct{ Source string }
		var definitions map[string]struct{ Environment string }
		if service[kind] == nil {
			continue
		}
		if json.Unmarshal(service[kind], &sources) != nil || json.Unmarshal(snapshot[kind], &definitions) != nil {
			return nil, errors.New("invalid resolved Compose config or secret sources")
		}
		for _, source := range sources {
			if definitions[source.Source].Environment != "" {
				return nil, errors.New("environment-backed Compose configs and secrets are not supported for an explicit image change")
			}
		}
	}
	var labels map[string]string
	if raw := service["labels"]; raw != nil && json.Unmarshal(raw, &labels) != nil {
		return nil, errors.New("invalid resolved Compose labels")
	}
	if labels == nil {
		labels = map[string]string{}
	}
	files := member.ComposeConfigFilesLabel
	if files == "" {
		files = strings.Join(member.ComposeConfigFiles, ",")
	}
	// Compose generates its own config-files label from --file -. Record the
	// original source separately for subsequent Services operations. A bare
	// 64-digit hex image ID is not a valid Docker repository/tag.
	escape := func(s string) string { return strings.ReplaceAll(s, "$", "$$") }
	labels[groups.PinnedComposeWorkingDirLabel] = escape(member.ComposeWorkingDir)
	labels[groups.PinnedComposeFilesLabel] = escape(files)
	labels[groups.PinnedComposeImageLabel] = escape(member.Image)
	service["labels"], _ = json.Marshal(labels)
	service["image"], _ = json.Marshal(strings.TrimPrefix(image, "sha256:"))
	model := make(composeSnapshot, len(snapshot))
	for key, value := range snapshot {
		model[key] = value
	}
	model["services"], _ = json.Marshal(services)
	return json.Marshal(model)
}

func (u *Updater) runSnapshot(ctx context.Context, dir string, args []string, input []byte, command ...string) error {
	runner, ok := u.runner.(privateInputRunner)
	if !ok {
		return errors.New("private Compose snapshot runner is not configured")
	}
	// Keep project name and working directory, but do not reload any of the
	// original YAML or .env when executing the frozen configuration.
	argv := append(slices.Clone(args[:4]), "--env-file", "/dev/null", "--file", "-")
	return runner.RunInput(ctx, dir, append(argv, command...), input)
}
