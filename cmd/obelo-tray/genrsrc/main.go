// Command genrsrc generates a Windows COFF resource object (.syso) embedding
// Obelo's multi-resolution icon, a PerMonitorV2 asInvoker application manifest,
// and a version-stamped VS_VERSION_INFO block.
//
// Usage (run right before `go build` for Windows release / installer builds):
//
//	go run ./cmd/obelo-tray/genrsrc \
//	  --version 0.2.0 \
//	  --arch amd64 \
//	  --out cmd/obelo-tray/rsrc_windows_amd64.syso
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/goozakdev/obelo-server/cmd/obelo-tray/internal/winres"
	"github.com/goozakdev/obelo-server/packaging/assets"
)

func main() {
	var (
		version      = flag.String("version", "0.0.0", "Version string stamped into VS_VERSION_INFO and manifest (e.g. 0.2.0)")
		arch         = flag.String("arch", "amd64", "Target Windows GOARCH (amd64, arm64, or 386)")
		outPath      = flag.String("out", "cmd/obelo-tray/rsrc_windows_amd64.syso", "Output .syso file path")
		iconPath     = flag.String("icon", "", "Optional .ico file path (defaults to embedded packaging/assets/obelo.ico)")
		company      = flag.String("company", "Obelo", "VS_VERSION_INFO CompanyName")
		description  = flag.String("description", "Obelo Media Server", "VS_VERSION_INFO FileDescription and manifest description")
		internalName = flag.String("internal-name", "obelo-tray", "VS_VERSION_INFO InternalName")
		origFilename = flag.String("original-filename", "obelo-tray.exe", "VS_VERSION_INFO OriginalFilename")
		productName  = flag.String("product-name", "Obelo Media Server", "VS_VERSION_INFO ProductName")
		assemblyName = flag.String("assembly-name", "Obelo.Tray", "Application manifest assemblyIdentity name")
	)
	flag.Parse()

	icoBytes := assets.WindowsICO
	if *iconPath != "" {
		var err error
		icoBytes, err = os.ReadFile(*iconPath)
		if err != nil {
			fatalf("reading icon %q: %v", *iconPath, err)
		}
	}

	versionInfo := winres.BuildVersionInfo(winres.VersionMetadata{
		Version:          *version,
		CompanyName:      *company,
		FileDescription:  *description,
		InternalName:     *internalName,
		OriginalFilename: *origFilename,
		ProductName:      *productName,
	})
	manifest := winres.BuildManifest(*assemblyName, *description, *version)

	coff, err := winres.BuildAppCOFF(winres.AppResourceSpec{
		Arch:        *arch,
		ICOData:     icoBytes,
		VersionInfo: versionInfo,
		Manifest:    manifest,
	})
	if err != nil {
		fatalf("building COFF resources: %v", err)
	}

	if dir := filepath.Dir(*outPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fatalf("creating output directory %q: %v", dir, err)
		}
	}
	if err := os.WriteFile(*outPath, coff, 0o644); err != nil {
		fatalf("writing %q: %v", *outPath, err)
	}
}

func fatalf(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, "genrsrc: "+format+"\n", args...)
	os.Exit(1)
}
