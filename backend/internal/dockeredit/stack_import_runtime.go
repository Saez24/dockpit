package dockeredit

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// parseImportedStack takes the normal parser path first. A draft that needs
// Compose context may be resolved against the existing Docker project; the
// env files read for that are returned for the import preview.
func (s *Service) parseImportedStack(ctx context.Context, actor, name string, raw []byte, readLog *hostEnvAudit) ([]byte, *StackDefinition, []StackFinding, map[string]*Inspect, []StackEnvFile, error) {
	def, findings, err := s.parseStackDraft(ctx, raw, name)
	if err != nil || def != nil || s.StackPrepareImported == nil || !slices.ContainsFunc(findings, requiresComposeContext) {
		return raw, def, findings, nil, nil, err
	}
	snapshots, err := s.snapshotStackImport(ctx, name)
	if err != nil {
		return nil, nil, nil, nil, nil, stackContextErr(ctx, err)
	}
	prepared, envFiles, findings := s.StackPrepareImported(ctx, raw, name, snapshots, loggedHostEnvReader(s.StackReadHostEnv, actor, readLog))
	if prepared == nil {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, nil, nil, stackContextErr(ctx, err)
		}
		if len(findings) == 1 && findings[0].Code == ErrCodeRateLimited {
			return nil, nil, nil, nil, nil, editErr(ErrCodeRateLimited, nil)
		}
		return nil, nil, findings, nil, nil, nil
	}
	def, findings, err = s.parseStackDraft(ctx, prepared, name)
	return prepared, def, findings, snapshots, envFiles, err
}

// hostEnvAudit collects what an import read from the host for the audit
// (E4, L3): the names of the files read and how many reads failed. It never
// holds contents, the directories the files were found in, or names of files
// read from UI releases (stack folders spec §11).
type hostEnvAudit struct {
	files    []string
	rejected int
	secret   int // files read from a secret root
	// ui counts the files read from UI releases, folderIDs names those
	// releases, inactive the discarded ones, each release once per import.
	ui        int
	folderIDs []string
	inactive  []InactiveRelease
}

// loggedHostEnvReader binds read to actor and records every read in log.
func loggedHostEnvReader(read HostEnvReader, actor string, log *hostEnvAudit) ProjectEnvReader {
	if read == nil {
		return nil
	}
	return func(ctx context.Context, projectDir, rel string) (HostEnvFile, error) {
		file, err := read(ctx, actor, projectDir, rel)
		if log == nil {
			return file, err
		}
		if in := file.Inactive; in != nil && !slices.ContainsFunc(log.inactive,
			func(o InactiveRelease) bool { return o.ID == in.ID }) {
			log.inactive = append(log.inactive, *in)
		}
		switch {
		case err == nil:
			// Of a UI release only the count and the folder id are audited.
			if file.FolderID == "" {
				log.files = append(log.files, file.Name)
			}
			if file.Secret {
				log.secret++
			}
			if file.FolderID != "" {
				log.ui++
				if !slices.Contains(log.folderIDs, file.FolderID) {
					log.folderIDs = append(log.folderIDs, file.FolderID)
				}
			}
		case ctx.Err() == nil:
			log.rejected++
		}
		return file, err
	}
}

func requiresComposeContext(f StackFinding) bool {
	return f.Code == "bind_relative" || f.Code == "key_unsupported" && strings.HasSuffix(f.Path, ".env_file")
}

func isPrimaryComposeContainer(labels map[string]string) bool {
	return labels["com.docker.compose.oneoff"] == "False" && labels["com.docker.compose.container-number"] == "1"
}

func (s *Service) snapshotStackImport(ctx context.Context, name string) (map[string]*Inspect, error) {
	inv, err := s.readStackInventoryWithAdoption(ctx, name, nil, true)
	if err != nil {
		return nil, err
	}
	if len(inv.containers) == 0 {
		return nil, editErr(ErrCodeStackNotFound, nil)
	}
	if len(inv.containers) > maxStackServices {
		return nil, editErr(ErrCodeStackAmbiguous, nil)
	}
	snapshots := make(map[string]*Inspect, len(inv.containers))
	for service, row := range inv.containers {
		if !reHex64.MatchString(row.ID) || !isPrimaryComposeContainer(row.Labels) {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		raw, err := s.Engine.ContainerInspect(ctx, row.ID, false)
		if errors.Is(err, ErrNotFound) {
			return nil, editErr(ErrCodeConflict, nil)
		}
		if err != nil {
			return nil, editErr(ErrCodeDockerUnavailable, nil)
		}
		in, err := ParseInspect(raw)
		if err != nil {
			return nil, editErr(ErrCodeStackUnsupported, nil)
		}
		labels := in.Config.Labels
		_, owned := labels[dockpitStackLabel]
		if in.ID != row.ID || strings.TrimPrefix(in.Name, "/") != stackContainerName(row) ||
			labels[composeProjectLabel] != name || labels[composeServiceLabel] != service ||
			owned || hasSwarmLabel(labels) || !isPrimaryComposeContainer(labels) {
			return nil, editErr(ErrCodeConflict, nil)
		}
		if _, ok := labels[composeWorkingDirLabel]; ok && s.imageDeclaresWorkingDir(ctx, in.ImageID) {
			// The image could have supplied the label: it is not Compose's
			// word for the project directory (E1). Fail closed.
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		snapshots[service] = in
	}
	return snapshots, nil
}

// composeWorkingDirLabel is the Compose label with the project directory.
const composeWorkingDirLabel = "com.docker.compose.project.working_dir"

// imageDeclaresWorkingDir reports whether the image carries the working_dir
// label itself. Any failure to find out counts as yes (fail closed).
func (s *Service) imageDeclaresWorkingDir(ctx context.Context, imageID string) bool {
	raw, err := s.Engine.ImageInspect(ctx, imageID)
	if err != nil {
		return true
	}
	img, err := ParseImage(raw)
	if err != nil {
		return true
	}
	_, declared := img.Labels[composeWorkingDirLabel]
	return declared
}
