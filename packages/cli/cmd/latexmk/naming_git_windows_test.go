package main

import "testing"

func TestNamingStateAcrossWindowsVolumes(t *testing.T) {
	opts := compileOptions{projectRoot: "D:/Paper", outDir: "d:/paper/Build"}
	opts.resourceCache.Directory = "C:/Users/Test/AppData/Local/latexmk/resources/v1"
	if !namingStateFile(opts, "build/.latexmk-live/current.json") {
		t.Fatal("different path casing exposed live state")
	}
	if namingStateFile(opts, "build/figure.pdf") {
		t.Fatal("cache on another volume hid a project file")
	}
	opts.resourceCache.Directory = "d:/paper/Archives"
	if !namingStateFile(opts, "archives/locked.tar.xz") || namingStateFile(opts, "archives-old/locked.tar.xz") {
		t.Fatal("cache directory comparison did not respect Windows path components")
	}
}
