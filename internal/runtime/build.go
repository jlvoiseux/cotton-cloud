package runtime

import (
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

type BuildRuntime struct {
	sourceDir  string
	dockerHost string
}

func NewBuildRuntime(sourceDir, dockerHost string) *BuildRuntime {
	return &BuildRuntime{
		sourceDir:  sourceDir,
		dockerHost: dockerHost,
	}
}

// BuildImage builds a Docker image from a build-project resource.
// Steps:
// 1. Copy source tree to temp dir
// 2. Apply _COTTON_SOURCE_PATCHES (generic test hook)
// 3. Apply env var replacements in source files
// 4. Run docker build
func (br *BuildRuntime) BuildImage(buildProject *core.Resource, imageName string) error {
	folderPath := ""
	if src, ok := buildProject.Spec["Source"].(map[string]any); ok {
		folderPath, _ = src["FolderPath"].(string)
	}

	srcDir := filepath.Join(br.sourceDir, folderPath)
	if _, err := os.Stat(srcDir); err != nil {
		return fmt.Errorf("source directory not found: %s: %w", srcDir, err)
	}

	// Step 1: Copy source tree to temp dir
	tmpDir, err := os.MkdirTemp("", "cotton-build-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := copyDir(srcDir, tmpDir); err != nil {
		return fmt.Errorf("copy source tree: %w", err)
	}

	// Step 2: Apply _COTTON_SOURCE_PATCHES
	if patches, ok := buildProject.Spec["_COTTON_SOURCE_PATCHES"].([]any); ok {
		for _, p := range patches {
			if pm, ok := p.(map[string]any); ok {
				file, _ := pm["file"].(string)
				find, _ := pm["find"].(string)
				replace, _ := pm["replace"].(string)
				if file != "" && find != "" {
					patchFile(filepath.Join(tmpDir, file), find, replace)
				}
			}
		}
	}

	// Step 3: Apply env var replacements
	if envVars, ok := buildProject.Spec["EnvironmentVariables"].(map[string]any); ok {
		for name, val := range envVars {
			valStr := fmt.Sprintf("%v", val)
			applyEnvVarPatches(tmpDir, name, valStr)
		}
	}

	// Step 4: Run docker build
	slog.Info("building Docker image", "image", imageName, "source", srcDir)
	cmd := exec.Command("docker", "build", "-t", imageName, tmpDir)
	if br.dockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+br.dockerHost)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker build failed: %s: %w", string(output), err)
	}

	slog.Info("Docker image built", "image", imageName)
	return nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relPath, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		dstPath := filepath.Join(dst, relPath)

		if d.IsDir() {
			return os.MkdirAll(dstPath, 0755)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		return os.WriteFile(dstPath, data, info.Mode())
	})
}

func patchFile(filePath, find, replace string) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		slog.Warn("patch: could not read file", "file", filePath, "error", err)
		return
	}
	patched := strings.ReplaceAll(string(data), find, replace)
	os.WriteFile(filePath, []byte(patched), 0644)
}

func applyEnvVarPatches(dir, varName, value string) {
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		// Skip binary and hidden files
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}

		content := string(data)
		modified := false

		// Replace <VAR_NAME> pattern (e.g. <SERVER_ALB_URL>)
		placeholder := "<" + varName + ">"
		if strings.Contains(content, placeholder) {
			content = strings.ReplaceAll(content, placeholder, value)
			modified = true
		}

		if modified {
			os.WriteFile(path, []byte(content), 0644)
		}
		return nil
	})
}
