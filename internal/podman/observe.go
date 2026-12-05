package podman

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func Observe(ctx context.Context) []Observation {
	if runtime.GOOS != "linux" {
		return nil
	}
	root, err := stateRoot()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var result []Observation
	for _, entry := range entries {
		r, err := readRecord(entry.Name())
		if err != nil {
			continue
		}
		index := len(r.Images) - 1
		c, err := inspect(ctx, r.name(index))
		if err != nil {
			// A stopped persistent slot can still start on the next login.
			// Reserve it until the operator explicitly removes its activation.
			if r.Persistent && r.verifyUnitSources() == nil && r.verifyUnits(ctx) == nil {
				found, checkErr := exists(ctx, "container", r.name(index))
				result = append(result, Observation{Profile: r.Profile, LaunchID: r.ID,
					Unit: r.endpointUnit(), Port: r.Port, Owned: checkErr == nil && !found, Endpoint: r.endpoint()})
			}
			continue
		}
		o := Observation{Profile: r.Profile, LaunchID: r.ID, Container: c, Port: r.Port, Endpoint: r.endpoint()}
		if r.Persistent {
			o.Unit = r.endpointUnit()
		}
		if _, err := r.verify(ctx, false); err == nil && (r.Persistent || r.Containers[index] != "") {
			o.Owned = !r.Persistent || (r.verifyUnits(ctx) == nil && r.verifyUnitSources() == nil)
		}
		if o.Owned {
			o.Publication = r.publish()
			o.ImageRef = r.Spec.Members[index].Image
		}
		result = append(result, o)
	}
	return result
}

func (r record) verifyUnitSources() error {
	dir, err := quadletDir()
	if err != nil {
		return err
	}
	for _, file := range r.units(false) {
		data, err := os.ReadFile(filepath.Join(dir, file.file))
		if err != nil || string(data) != file.content {
			return fmt.Errorf("source for Quadlet %s changed", file.file)
		}
	}
	return nil
}

func verifiedRecord(ctx context.Context, launch, apiID string) (record, []Container, error) {
	r, err := readRecord(launch)
	if err != nil {
		return r, nil, err
	}
	containers, err := r.verify(ctx, false)
	if err != nil {
		return r, nil, err
	}
	if containers[len(containers)-1].ID != apiID {
		return r, nil, errors.New("API container changed after approval")
	}
	if r.Persistent {
		if err := r.verifyUnitSources(); err != nil {
			return r, nil, err
		}
		if err := r.verifyUnits(ctx); err != nil {
			return r, nil, err
		}
	}
	return r, containers, nil
}

func Recovery(ctx context.Context, launch, apiID string) (*Launch, error) {
	if apiID == "" {
		r, err := readRecord(launch)
		if err != nil {
			return nil, err
		}
		if !r.Persistent {
			return nil, errors.New("missing API container for a nonpersistent Podman launch")
		}
		if err := r.verifyUnitSources(); err != nil {
			return nil, err
		}
		if err := r.verifyUnits(ctx); err != nil {
			return nil, err
		}
		for i := range r.Images {
			found, err := exists(ctx, "container", r.name(i))
			if err != nil || found {
				return nil, fmt.Errorf("cannot confirm absence of Podman container %s", r.name(i))
			}
		}
		for _, file := range r.units(false) {
			state, err := systemctl(ctx, "show", "-p", "ActiveState", "--value", file.unit)
			if err != nil || (state != "failed" && state != "inactive") {
				return nil, fmt.Errorf("cannot confirm Quadlet %s is inactive", file.unit)
			}
		}
		return &Launch{record: r, restoreInactive: true}, nil
	}
	r, containers, err := verifiedRecord(ctx, launch, apiID)
	if err != nil {
		return nil, err
	}
	for i, container := range containers {
		if !imageID.MatchString(container.Image) {
			return nil, errors.New("cannot establish previous Podman image ID")
		}
		if found, err := exists(ctx, "image", container.Image); err != nil || !found {
			return nil, errors.New("previous Podman image is unavailable for rollback")
		}
		r.Images[i] = normalizeImageID(container.Image)
		for _, path := range r.Spec.Members[i].BindSources() {
			if _, err := os.Stat(path); err != nil {
				return nil, fmt.Errorf("not recoverable: bind source: %w", err)
			}
		}
	}
	return &Launch{record: r}, nil
}

func Stop(ctx context.Context, launch, apiID string) error {
	if apiID == "" {
		r, err := readRecord(launch)
		if err != nil {
			return err
		}
		if !r.Persistent {
			return errors.New("cannot stop a Podman launch without verified ownership")
		}
		if found, err := exists(ctx, "container", r.name(len(r.Images)-1)); err != nil || found {
			return errors.New("API container changed after approval")
		}
		return r.stop(ctx, false)
	}
	r, _, err := verifiedRecord(ctx, launch, apiID)
	if err != nil {
		return err
	}
	return r.stop(ctx, false)
}

// ActiveBindSources records even external container mounts. Failure to inspect
// the local store must not be used as evidence that an asset is unreferenced.
func ActiveBindSources(ctx context.Context) ([]string, error) {
	if runtime.GOOS != "linux" {
		return nil, nil
	}
	if _, err := exec.LookPath("podman"); errors.Is(err, exec.ErrNotFound) {
		return nil, nil
	}
	ids, err := output(ctx, "podman", "ps", "--no-trunc", "--format", "{{.ID}}")
	if err != nil {
		return nil, fmt.Errorf("cannot inspect active Podman mounts: %w", err)
	}
	var paths []string
	for _, id := range strings.Fields(ids) {
		c, err := inspect(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("cannot inspect active Podman mounts: %w", err)
		}
		for _, mount := range c.Mounts {
			if mount.Type == "bind" && filepath.IsAbs(mount.Source) {
				paths = append(paths, mount.Source)
			}
		}
	}
	return paths, nil
}
