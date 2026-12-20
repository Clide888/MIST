// License: GPLv3 Copyright: 2023, Kovid Goyal, <kovid at kovidgoyal.net>

package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	folder                     = "dependencies"
	fonts_folder               = "fonts"
	macos_prefix               = "/Users/Shared/kitty-build/sw/sw"
	macos_python               = "python/Python.framework/Versions/Current/bin/python3"
	macos_python_framework     = "python/Python.framework/Versions/Current/Python"
	macos_python_framework_exe = "python/Python.framework/Versions/Current/Resources/Python.app/Contents/MacOS/Python"
	NERD_URL                   = "https://github.com/ryanoasis/nerd-fonts/releases/latest/download/NerdFontsSymbolsOnly.tar.xz"
)

func root_dir() string {
	f, e := filepath.Abs(filepath.Join(folder, runtime.GOOS+"-"+runtime.GOARCH))
	if e != nil {
		exit(e)
	}
	return f
}

func fonts_dir() string {
	f, e := filepath.Abs(fonts_folder)
	if e != nil {
		exit(e)
	}
	return f
}

var _ = fmt.Print

func exit(x any) {
	switch v := x.(type) {
	case error:
		if v == nil {
			os.Exit(0)
		}
		var ee *exec.ExitError
		if errors.As(v, &ee) {
			os.Exit(ee.ExitCode())
		}
	case string:
		if v == "" {
			os.Exit(0)
		}
	case int:
		os.Exit(v)
	}
	fmt.Fprintf(os.Stderr, "\x1b[31mError\x1b[m: %s\n", x)
	os.Exit(1)
}

// download deps {{{

type dependency struct {
	path     string
	basename string
	is_id    bool
}

func lines(exe string, cmd ...string) []string {
	c := exec.Command(exe, cmd...)
	c.Stderr = os.Stderr
	out, err := c.Output()
	if err != nil {
		exit(fmt.Errorf("Failed to run '%s' with error: %w", strings.Join(append([]string{exe}, cmd...), " "), err))
	}
	ans := []string{}
	for s := bufio.NewScanner(bytes.NewReader(out)); s.Scan(); {
		ans = append(ans, s.Text())
	}
	return ans
}

func get_dependencies(path string) (ans []dependency) {
	a := lines("otool", "-D", path)
	install_name := strings.TrimSpace(a[len(a)-1])
	for _, line := range lines("otool", "-L", path) {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "compatibility") && !strings.HasSuffix(line, ":") {
			before, _, _ := strings.Cut(line, "(")
			dep := strings.TrimSpace(before)
			ans = append(ans, dependency{path: dep, is_id: dep == install_name})
		}
	}
	return
}

func get_local_dependencies(path string) (ans []dependency) {
	for _, dep := range get_dependencies(path) {
		for _, y := range []string{filepath.Join(macos_prefix, "lib") + "/", filepath.Join(macos_prefix, "python", "Python.framework") + "/", "@rpath/"} {
			if strings.HasPrefix(dep.path, y) {
				if y == "@rpath/" {
					dep.basename = "lib/" + dep.path[len(y):]
				} else {
					y = macos_prefix + "/"
					dep.basename = dep.path[len(y):]
				}
				ans = append(ans, dep)
				break
			}
		}
	}
	return
}

func change_dep(path string, dep dependency) {
	cmd := []string{}
	fid := filepath.Join(root_dir(), dep.basename)
	if dep.is_id {
		cmd = append(cmd, "-id", fid)
	} else {
		cmd = append(cmd, "-change", dep.path, fid)
	}
	cmd = append(cmd, path)
	c := exec.Command("install_name_tool", cmd...)
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		exit(fmt.Errorf("Failed to run command '%s' with error: %w", strings.Join(c.Args, " "), err))
	}
}

func fix_dependencies_in_lib(path string) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		exit(err)
	}
	if s, err := os.Stat(path); err != nil {
		exit(err)
	} else if err := os.Chmod(path, s.Mode().Perm()|0o200); err != nil {
		exit(err)
	}
	for _, dep := range get_local_dependencies(path) {
		change_dep(path, dep)
	}
	if ldeps := get_local_dependencies(path); len(ldeps) > 0 {
		exit(fmt.Errorf("Failed to fix local dependencies in: %s", path))
	}
}

func cached_download(url string) string {
	fname := filepath.Base(url)
	fmt.Println("Downloading", fname)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		exit(err)
	}
	etag_file := filepath.Join(folder, fname+".etag")
	if etag, err := os.ReadFile(etag_file); err == nil {
		if _, err := os.Stat(filepath.Join(folder, fname)); err == nil {
			req.Header.Add("If-None-Match", string(etag))
		}
	}

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		exit(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotModified {
			return filepath.Join(folder, fname)
		}
		exit(fmt.Errorf("The server responded with the HTTP error: %s", resp.Status))
	}
	f, err := os.Create(filepath.Join(folder, fname))
	if err != nil {
		exit(err)
	}
	defer f.Close()
	if _, err := io.Copy(f, resp.Body); err != nil {
		exit(fmt.Errorf("Failed to download file with error: %w", err))
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		if err := os.WriteFile(etag_file, []byte(etag), 0o644); err != nil {
			exit(err)
		}
	}
	return f.Name()
}

func relocate_pkgconfig(path, old_prefix, new_prefix string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	replacement := new_prefix
	if filepath.Ext(path) == ".pc" {
		// pkg-config tokenizes Cflags/Libs on unescaped whitespace, so a
		// prefix containing a space must have that space backslash-escaped,
		// otherwise `pkg-config --cflags`/`--libs` silently truncates the
		// path at the first space, breaking the build whenever the checkout
		// lives under a directory with a space in its name.
		replacement = strings.NewReplacer(`\`, `\\`, ` `, `\ `).Replace(new_prefix)
	}
	nraw := bytes.ReplaceAll(raw, []byte(old_prefix), []byte(replacement))
	return os.WriteFile(path, nraw, 0o644)
}

func chdir_to_base() {
	_, filename, _, _ := runtime.Caller(0)
	base_dir := filepath.Dir(filepath.Dir(filename))
	if err := os.Chdir(base_dir); err != nil {
		exit(err)
	}
}

func dependencies_for_docs() {
	// Bootstrap the full dependency bundle first when this tree has not been
	// built yet (a fresh clone/zip has no dependencies/ folder and no bundled
	// python) — otherwise downloading get-pip.py and running the bundled
	// python both fail.
	if _, err := os.Stat(filepath.Join(root_dir(), "bin", "python")); err != nil {
		dependencies(nil)
	}
	fmt.Println("Downloading get-pip.py")
	rq, err := http.Get("https://bootstrap.pypa.io/get-pip.py")
	if err != nil {
		exit(err)
	}
	defer rq.Body.Close()
	if rq.StatusCode != http.StatusOK {
		exit(fmt.Errorf("Server responded with HTTP error: %s", rq.Status))
	}
	gp, err := os.Create(filepath.Join(folder, "get-pip.py"))
	if err != nil {
		exit(err)
	}
	defer gp.Close()
	if _, err = io.Copy(gp, rq.Body); err != nil {
		exit(err)
	}
	python := setup_to_run_python()

	run := func(exe string, args ...string) {
		c := exec.Command(exe, args...)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			exit(err)
		}
	}
	run(python, gp.Name())
	run(python, "-m", "pip", "install", "-r", "docs/requirements.txt")
}

func dependencies(args []string) {
	chdir_to_base()
	nf := flag.NewFlagSet("deps", flag.ExitOnError)
	docsptr := nf.Bool("for-docs", false, "download the dependencies needed to build the documentation")
	if err := nf.Parse(args); err != nil {
		exit(err)
	}
	if *docsptr {
		dependencies_for_docs()
		fmt.Println("Dependencies needed to generate documentation have been installed. Build docs with ./dev.sh docs")
		exit(0)
	}
	data, err := os.ReadFile(".github/workflows/ci.py")
	if err != nil {
		exit(err)
	}
	pat := regexp.MustCompile("BUNDLE_URL = '(.+?)'")
	prefix := "/sw/sw"
	var url string
	if m := pat.FindStringSubmatch(string(data)); len(m) < 2 {
		exit("Failed to find BUNDLE_URL in ci.py")
	} else {
		url = m[1]
	}
	var which string
	switch runtime.GOOS {
	case "darwin":
		prefix = macos_prefix
		which = "macos"
	case "linux":
		which = "linux"
		switch runtime.GOARCH {
		case "amd64":
		case "arm64", "arm64be":
			url = strings.Replace(url, "-64.", "-arm64.", 1)
		default:
			exit(fmt.Sprintf("Pre-built binaries are not available for the %s architecture", runtime.GOARCH))
		}
	}
	if which == "" {
		exit("Prebuilt dependencies are only available for Linux and macOS")
	}
	url = strings.Replace(url, "{}", which, 1)
	if err := os.RemoveAll(root_dir()); err != nil {
		exit(err)
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		exit(err)
	}
	tarfile, _ := filepath.Abs(cached_download(url))
	root := root_dir()
	if err := os.MkdirAll(root, 0o755); err != nil {
		exit(err)
	}
	cmd := exec.Command("tar", "xf", tarfile)
	cmd.Dir = root
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		exit(err)
	}
	if runtime.GOOS == "darwin" {
		fix_dependencies_in_lib(filepath.Join(root, macos_python))
		fix_dependencies_in_lib(filepath.Join(root, macos_python_framework))
		fix_dependencies_in_lib(filepath.Join(root, macos_python_framework_exe))
	}
	if err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			name := d.Name()
			ext := filepath.Ext(name)
			if ext == ".pc" || (ext == ".py" && strings.HasPrefix(name, "_sysconfigdata_")) {
				err = relocate_pkgconfig(path, prefix, root)
			}
			// remove libfontconfig so that we use the system one because
			// different distros stupidly use different fontconfig configuration dirs
			if strings.HasPrefix(name, "libfontconfig.so") {
				os.Remove(path)
			}
			if runtime.GOOS == "darwin" {
				if ext == ".so" || ext == ".dylib" {
					fix_dependencies_in_lib(path)
				}
			}
		}
		return err
	}); err != nil {
		exit(err)
	}
	tarfile, _ = filepath.Abs(cached_download(NERD_URL))
	root = fonts_dir()
	if err := os.MkdirAll(root, 0o755); err != nil {
		exit(err)
	}
	cmd = exec.Command("tar", "xf", tarfile, "SymbolsNerdFontMono-Regular.ttf")
	cmd.Dir = root
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		exit(err)
	}

	fmt.Println(`Dependencies downloaded. Now build mist with: ./dev.sh build`)
}

// }}}

func prepend(env_var, path string) {
	val := os.Getenv(env_var)
	if val != "" {
		val = string(filepath.ListSeparator) + val
	}
	os.Setenv(env_var, path+val)
}

func setup_to_run_python() (python string) {
	root := root_dir()
	for _, x := range os.Environ() {
		if strings.HasPrefix(x, "PYTHON") {
			a, _, _ := strings.Cut(x, "=")
			os.Unsetenv(a)
		}
	}
	switch runtime.GOOS {
	case "linux":
		prepend("LD_LIBRARY_PATH", filepath.Join(root, "lib"))
		os.Setenv("PYTHONHOME", root)
		python = filepath.Join(root, "bin", "python")
	case `darwin`:
		python = filepath.Join(root, macos_python)
	default:
		exit("Building is only supported on Linux and macOS")
	}
	return
}

func build(args []string) {
	chdir_to_base()
	if _, err := os.Stat(folder); err != nil {
		dependencies(nil)
	}
	root := root_dir()
	os.Setenv("DEVELOP_ROOT", root)
	os.Setenv("SLANGC", filepath.Join(root, "bin", "slangc"))
	prepend("PKG_CONFIG_PATH", filepath.Join(root, "lib", "pkgconfig"))
	if runtime.GOOS == "darwin" {
		os.Setenv("PKGCONFIG_EXE", filepath.Join(root, "bin", "pkg-config"))
	}
	python := setup_to_run_python()
	args = append([]string{"setup.py", "develop"}, args...)
	cmd := exec.Command(python, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "The following build command failed:", python, strings.Join(args, " "))
		exit(err)
	}
	fmt.Println("Build successful. Run mist as: kitty/launcher/mist")
}

func docs(args []string) {
	python := setup_build_env()
	nf := flag.NewFlagSet("deps", flag.ExitOnError)
	livereload := nf.Bool("live-reload", false, "build the docs and make them available via s local server with live reloading for ease of development")
	failwarn := nf.Bool("fail-warn", false, "make warnings fatal when building the docs")
	if err := nf.Parse(args); err != nil {
		exit(err)
	}
	exe := filepath.Join(root_dir(), "bin", "sphinx-build")
	if _, err := os.Stat(exe); err != nil {
		// installs the doc requirements (bootstrapping the dependency
		// bundle first if this tree has not been built yet)
		dependencies_for_docs()
	}
	ensure_built(python)
	aexe := filepath.Join(root_dir(), "bin", "sphinx-autobuild")
	target := "docs"

	if *livereload {
		target = "develop-docs"
	}
	cmd := []string{target, "SPHINXBUILD=" + exe, "SPHINXAUTOBUILD=" + aexe}
	if *failwarn {
		cmd = append(cmd, "FAIL_WARN=1")
	}
	c := exec.Command("make", cmd...)
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	err := c.Run()
	if err != nil {
		exit(err)
	}
	fmt.Println("docs successfully built")
}

// Packaging the build output into native distro packages
// {{{1

const package_usage = `Expected the distro to package for to be 'fedora', 'debian' or 'arch'
Usage: ./dev.sh package <distro>   (same as: ./dev.sh --as <distro>)`

const rpm_spec_template = `Name:           mist
Version:        @VERSION@
Release:        1%{?dist}
Summary:        My Incredibly shitty terminal
License:        GPL-3.0-or-later
URL:            https://github.com/Clide888/MIST
BuildArch:      @ARCH@
AutoReqProv:    no
Requires:       glibc
Conflicts:      kitty

%description
A streamlined fork of the kitty terminal emulator with fluid adaptive
rendering, typing and cursor animations and process-aware exclusion.

%install
rm -rf %{buildroot}
mkdir -p %{buildroot}
cp -a @STAGE@/. %{buildroot}/

%files
%defattr(-,root,root,-)
@FILES@

%changelog
* Sat Dec 19 2026 Clide888 <210947711+Clide888@users.noreply.github.com> - @VERSION@-1
- Initial packaging of Mist, a streamlined fork of the kitty terminal emulator
`

const pkgbuild_template = `pkgname=mist
pkgver=@VERSION@
pkgrel=1
pkgdesc='My Incredibly shitty terminal'
arch=('@ARCH@')
url='https://github.com/Clide888/MIST'
license=('GPL3')
depends=('glibc')
conflicts=('kitty')

package() {
  cp -a @STAGE@/. "$pkgdir"/
}
`

func parse_distro_arg(args []string) string {
	for i, a := range args {
		if a == "--as" && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, "--as="); ok {
			return v
		}
	}
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func parse_package_version(data []byte) string {
	m := regexp.MustCompile(`Version\((\d+),\s*(\d+),\s*(\d+)\)`).FindSubmatch(data)
	if m == nil {
		exit("Could not parse the version from kitty/constants.py")
	}
	return fmt.Sprintf("%s.%s.%s", m[1], m[2], m[3])
}

func package_version() string {
	data, err := os.ReadFile(filepath.Join("kitty", "constants.py"))
	if err != nil {
		exit(err)
	}
	return parse_package_version(data)
}

func deb_arch() string {
	switch runtime.GOARCH {
	case "386":
		return "i386"
	}
	return runtime.GOARCH
}

func rpm_arch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return runtime.GOARCH
}

func pkg_arch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "386":
		return "i686"
	}
	return runtime.GOARCH
}

func run_tool(exe string, args ...string) {
	c := exec.Command(exe, args...)
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		exit(fmt.Errorf("Failed to run '%s' with error: %w",
			strings.Join(append([]string{exe}, args...), " "), err))
	}
}

// Packager tools must not see the build environment: LD_LIBRARY_PATH
// pointing at the bundled libraries makes every system tool rpmbuild runs
// (grep, find, mkdir, …) load them and print "no version information
// available" warnings on stderr — and rpm's check-buildroot appends both
// stdout AND stderr of grep to its capture file, so any warning is
// mistaken for a path leak and aborts the build.
func packager_env() []string {
	env := make([]string, 0, len(os.Environ()))
	for _, x := range os.Environ() {
		key, _, _ := strings.Cut(x, "=")
		if key == "LD_LIBRARY_PATH" || key == "DEVELOP_ROOT" || key == "SLANGC" || strings.HasPrefix(key, "PYTHON") {
			continue
		}
		env = append(env, x)
	}
	return env
}

func run_packager(exe string, args ...string) {
	c := exec.Command(exe, args...)
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Env = packager_env()
	if err := c.Run(); err != nil {
		exit(fmt.Errorf("Failed to run '%s' with error: %w",
			strings.Join(append([]string{exe}, args...), " "), err))
	}
}

func copy_tree(from, to string) {
	run_tool("cp", "-a", from+"/.", to)
}

func top_level_entries(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		exit(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, "/"+e.Name())
	}
	return names
}

func shell_quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func move_to(src, dest_dir string) string {
	dest := filepath.Join(dest_dir, filepath.Base(src))
	os.Remove(dest) // best effort: allow overwriting a previous package
	if err := os.Rename(src, dest); err != nil {
		exit(err)
	}
	return dest
}

func package_debian(stage, out_dir, version string) string {
	if _, err := exec.LookPath("dpkg-deb"); err != nil {
		exit("dpkg-deb not found on PATH. To build .deb packages install it (Debian/Ubuntu: apt install dpkg)")
	}
	root := filepath.Join(out_dir, "deb-root")
	if err := os.RemoveAll(root); err != nil {
		exit(err)
	}
	copy_tree(stage, root)
	control_dir := filepath.Join(root, "DEBIAN")
	if err := os.MkdirAll(control_dir, 0o755); err != nil {
		exit(err)
	}
	control := strings.NewReplacer(
		"@VERSION@", version,
		"@ARCH@", deb_arch(),
	).Replace(`Package: mist
Version: @VERSION@
Architecture: @ARCH@
Maintainer: Clide888 <210947711+Clide888@users.noreply.github.com>
Section: utils
Priority: optional
Depends: libc6
Conflicts: kitty
Homepage: https://github.com/Clide888/MIST
Description: My Incredibly shitty terminal
 A streamlined fork of the kitty terminal emulator with fluid adaptive
 rendering, typing and cursor animations and process-aware exclusion.
`)
	if err := os.WriteFile(filepath.Join(control_dir, "control"), []byte(control), 0o644); err != nil {
		exit(err)
	}
	deb := filepath.Join(out_dir, fmt.Sprintf("mist_%s_%s.deb", version, deb_arch()))
	run_packager("dpkg-deb", "--build", "--root-owner-group", root, deb)
	return deb
}

func package_fedora(stage, out_dir, version string) string {
	if _, err := exec.LookPath("rpmbuild"); err != nil {
		exit("rpmbuild not found on PATH. To build .rpm packages install it (Fedora: dnf install rpm-build, Debian/Ubuntu: apt install rpm)")
	}
	rpm_root := filepath.Join(out_dir, "rpm")
	for _, sub := range []string{"SPECS", "RPMS", "BUILD", "SRPMS", "BUILDROOT"} {
		if err := os.MkdirAll(filepath.Join(rpm_root, sub), 0o755); err != nil {
			exit(err)
		}
	}
	spec := strings.NewReplacer(
		"@VERSION@", version,
		"@ARCH@", rpm_arch(),
		"@STAGE@", shell_quote(stage),
		"@FILES@", strings.Join(top_level_entries(stage), "\n"),
	).Replace(rpm_spec_template)
	spec_path := filepath.Join(rpm_root, "SPECS", "mist.spec")
	if err := os.WriteFile(spec_path, []byte(spec), 0o644); err != nil {
		exit(err)
	}
	run_packager("rpmbuild", "-bb",
		"--define", "_topdir "+rpm_root,
		"--define", "debug_package %{nil}",
		"--define", "_build_id_links none",
		spec_path)
	matches, err := filepath.Glob(filepath.Join(rpm_root, "RPMS", "*", "mist-*.rpm"))
	if err != nil || len(matches) == 0 {
		exit("rpmbuild did not produce an rpm package")
	}
	return move_to(matches[0], out_dir)
}

func package_arch(stage, out_dir, version string) string {
	if os.Geteuid() == 0 {
		exit("makepkg refuses to run as root. Run ./dev.sh package arch as a normal user.")
	}
	if _, err := exec.LookPath("makepkg"); err != nil {
		exit("makepkg not found on PATH. To build Arch packages install it (pacman -S base-devel)")
	}
	build_dir := filepath.Join(out_dir, "arch-build")
	if err := os.RemoveAll(build_dir); err != nil {
		exit(err)
	}
	if err := os.MkdirAll(build_dir, 0o755); err != nil {
		exit(err)
	}
	pkgbuild := strings.NewReplacer(
		"@VERSION@", version,
		"@ARCH@", pkg_arch(),
		"@STAGE@", shell_quote(stage),
	).Replace(pkgbuild_template)
	if err := os.WriteFile(filepath.Join(build_dir, "PKGBUILD"), []byte(pkgbuild), 0o644); err != nil {
		exit(err)
	}
	c := exec.Command("makepkg", "-f")
	c.Dir = build_dir
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Env = packager_env()
	if err := c.Run(); err != nil {
		exit(fmt.Errorf("Failed to run makepkg with error: %w", err))
	}
	matches, err := filepath.Glob(filepath.Join(build_dir, "mist-*.pkg.tar.*"))
	if err != nil || len(matches) == 0 {
		exit("makepkg did not produce a package")
	}
	return move_to(matches[0], out_dir)
}

// Shared setup for commands that may need to build things: chdir into the
// kitty checkout, ensure the dependency bundle exists, set up the
// environment for the bundled python and return its path.
func setup_build_env() string {
	chdir_to_base()
	if _, err := os.Stat(folder); err != nil {
		dependencies(nil)
	}
	root := root_dir()
	os.Setenv("DEVELOP_ROOT", root)
	os.Setenv("SLANGC", filepath.Join(root, "bin", "slangc"))
	prepend("PKG_CONFIG_PATH", filepath.Join(root, "lib", "pkgconfig"))
	if runtime.GOOS == "darwin" {
		os.Setenv("PKGCONFIG_EXE", filepath.Join(root, "bin", "pkg-config"))
	}
	return setup_to_run_python()
}

// docs/conf.py imports kitty.fast_data_types — the compiled C extension —
// so the docs cannot be built until the extension is.
func ensure_built(python string) {
	matches, err := filepath.Glob(filepath.Join("kitty", "fast_data_types*.so"))
	if err != nil {
		exit(err)
	}
	if len(matches) == 0 {
		fmt.Println("The C extension is not built yet, running setup.py develop ...")
		run_tool(python, "setup.py", "develop")
	}
}

// package() builds the documentation itself with a plain `make docs` when
// docs/_build/html is missing. That runs whatever sphinx-build is on PATH,
// which inherits PYTHONHOME pointing at the bundled python — if the system
// python version differs, the interpreter dies at startup with
// "Fatal Python error: Failed to import encodings module". Build the docs
// here first with the bundled sphinx-build (exactly like `./dev.sh docs`
// does), so package() finds them and skips its own broken build.
func ensure_package_docs(python string) {
	for _, p := range []string{
		filepath.Join("docs", "_build", "html"),
		filepath.Join("docs", "_build", "man"),
	} {
		if _, err := os.Stat(p); err != nil {
			sphinx := filepath.Join(root_dir(), "bin", "sphinx-build")
			if _, err := os.Stat(sphinx); err != nil {
				fmt.Println("Installing documentation dependencies ...")
				dependencies_for_docs()
			}
			ensure_built(python)
			run_tool("make", "docs", "SPHINXBUILD="+sphinx)
			return
		}
	}
}

func package_distro(args []string) {
	if runtime.GOOS != "linux" {
		exit("Packaging is only supported on Linux")
	}
	distro := strings.ToLower(parse_distro_arg(args))
	switch distro {
	case "deb", "debian":
		distro = "debian"
	case "rpm", "fedora":
		distro = "fedora"
	case "arch", "archlinux":
		distro = "arch"
	default:
		exit(package_usage)
	}
	python := setup_build_env()
	ensure_package_docs(python)
	// Stage the build output as an FHS tree under dist/stage
	stage := filepath.Join("dist", "stage")
	if err := os.RemoveAll(stage); err != nil {
		exit(err)
	}
	run_tool(python, "setup.py", "linux-package", "--prefix", stage)
	version := package_version()
	stage_abs, err := filepath.Abs(stage)
	if err != nil {
		exit(err)
	}
	out_dir, err := filepath.Abs("dist")
	if err != nil {
		exit(err)
	}
	var pkg string
	switch distro {
	case "debian":
		pkg = package_debian(stage_abs, out_dir, version)
	case "fedora":
		pkg = package_fedora(stage_abs, out_dir, version)
	case "arch":
		pkg = package_arch(stage_abs, out_dir, version)
	}
	fmt.Println("Created package:", pkg)
}

func main() {
	if len(os.Args) < 2 {
		exit(`Expected "deps", "build", "docs" or "package" subcommands`)
	}
	if v, ok := strings.CutPrefix(os.Args[1], "--as="); ok {
		package_distro([]string{v})
		return
	}
	switch os.Args[1] {
	case "deps":
		dependencies(os.Args[2:])
	case "build":
		build(os.Args[2:])
	case "docs":
		docs(os.Args[2:])
	case "package", "--as":
		package_distro(os.Args[2:])
	case "-h", "--help":
		fmt.Fprintln(os.Stderr, `Usage: ./dev.sh [build|deps|docs|package] [options...]
package packs the build output into a native distro package:
  ./dev.sh package <distro>   (same as: ./dev.sh --as <distro>)
  <distro> is one of: fedora, debian, arch
  requires the distro's native packager: rpmbuild, dpkg-deb or makepkg`)
	default:
		exit(`Expected "deps", "build", "docs" or "package" subcommands`)
	}
}
