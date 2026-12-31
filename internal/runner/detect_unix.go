//go:build unix

package runner

import "os/exec"

func shellExecutables(id string) []string {
	var names []string
	switch id {
	case "bash":
		names = []string{"bash"}
	case "sh":
		names = []string{"sh"}
	case "powershell":
		names = []string{"pwsh", "powershell"}
	default:
		return nil
	}
	var paths []string
	for _, name := range names {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		paths = appendUniquePath(paths, path)
	}
	return paths
}

func platformShellRecipes() []shellRecipe {
	return nil
}
