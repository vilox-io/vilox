package main

import (
	"context"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/android"
	"dev.vilox/engine/internal/providers/harmony"
	"dev.vilox/engine/internal/providers/ios"
)

func runAppSource(args []string) error {
	if len(args) != 2 {
		return errors.New("APP_SOURCE_ARGUMENTS_INVALID")
	}
	fd, err := strconv.Atoi(args[1])
	if err != nil || fd < 3 {
		return errors.New("APP_SOURCE_READY_FD_INVALID")
	}
	return appsource.Run(args[0], fd, func(ctx context.Context, s appsource.Spec, c providers.AppCommands) error {
		var manager providers.AppManager
		switch s.Device.Platform {
		case "android":
			manager = android.New(providers.InstalledTool("adb"), nil, "")
		case "ios":
			manager = ios.New(providers.InstalledTool("xcrun"), nil)
		case "harmony":
			harmonyTool, harmonyToolErr := providers.InstalledToolE("hdc")
			if harmonyToolErr != nil {
				return harmonyToolErr
			}
			manager = harmony.New(harmonyTool, nil)
		default:
			return providers.RejectApp(errors.New("APP_MANAGEMENT_UNSUPPORTED"))
		}
		_, err := manager.ExecuteApp(ctx, s.Device, s.Request, c)
		return err
	})
}
