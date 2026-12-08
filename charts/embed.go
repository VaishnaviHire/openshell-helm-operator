/*
Copyright 2026 OpenShell spike.
*/

package charts

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
)

//go:embed all:openshell
var FS embed.FS

// Versions shipped in this operator image.
var Versions = []string{"0.1.10", "0.1.11"}

// LoadAll loads every embedded gateway chart keyed by Chart.yaml version.
func LoadAll() (map[string]*chart.Chart, error) {
	out := make(map[string]*chart.Chart, len(Versions))
	for _, v := range Versions {
		ch, err := Load(v)
		if err != nil {
			return nil, fmt.Errorf("load chart %s: %w", v, err)
		}
		out[v] = ch
	}
	return out, nil
}

// Load returns one embedded chart by version directory name.
func Load(version string) (*chart.Chart, error) {
	root := path.Join("openshell", version)
	var files []*loader.BufferedFile
	err := fs.WalkDir(FS, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(p, root+"/")
		if rel == p {
			return fmt.Errorf("path %s not under %s", p, root)
		}
		if strings.HasPrefix(rel, "tests/") {
			return nil
		}
		data, err := FS.ReadFile(p)
		if err != nil {
			return err
		}
		files = append(files, &loader.BufferedFile{Name: rel, Data: data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no files for chart %s", version)
	}
	return loader.LoadFiles(files)
}
