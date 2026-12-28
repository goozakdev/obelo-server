//go:build windows

package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows/registry"
)

// isStartAtLoginEnabled reports whether HKCU\Software\Microsoft\Windows\CurrentVersion\Run
// has an "Obelo" entry pointing to exePath.
func isStartAtLoginEnabled(exePath string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runRegistryPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()

	val, _, err := k.GetStringValue(runRegistryValueName)
	if err != nil {
		return false
	}
	return isRunRegistryValueMatching(val, exePath)
}

// setStartAtLogin creates or removes the HKCU\...\Run "Obelo" value for exePath.
func setStartAtLogin(exePath string, enable bool) error {
	if enable {
		val := formatRunRegistryValue(exePath)
		if val == "" {
			return errors.New("empty executable path")
		}
		k, _, err := registry.CreateKey(registry.CURRENT_USER, runRegistryPath, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("opening HKCU\\%s: %w", runRegistryPath, err)
		}
		defer func() { _ = k.Close() }()

		if err := k.SetStringValue(runRegistryValueName, val); err != nil {
			return fmt.Errorf("setting %s: %w", runRegistryValueName, err)
		}
		return nil
	}

	k, err := registry.OpenKey(registry.CURRENT_USER, runRegistryPath, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("opening HKCU\\%s: %w", runRegistryPath, err)
	}
	defer func() { _ = k.Close() }()

	if err := k.DeleteValue(runRegistryValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("deleting %s: %w", runRegistryValueName, err)
	}
	return nil
}
