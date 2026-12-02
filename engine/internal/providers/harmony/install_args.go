package harmony

func harmonyInstallArgs(device, artifact string) []string {
	return harmonyInstallArgsFor(device, artifact, true)
}

func harmonyInstallArgsFor(device, artifact string, grantPermissions bool) []string {
	args := []string{"-t", device, "install", "-r"}
	if grantPermissions {
		args = append(args, "-g")
	}
	return append(args, artifact)
}
