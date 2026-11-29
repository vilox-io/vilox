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
	return appsource.Run(args[0], fd, func(ctx context.Context, s appsource.Spec, c providers.AppCommands) (string, error) {
		var manager providers.AppManager
		switch s.Device.Platform {
		case "android":
			manager = android.New(providers.InstalledTool("adb"), nil)
		case "ios":
			manager = ios.New(providers.InstalledTool("xcrun"), nil)
		case "harmony":
			harmonyTool, harmonyToolErr := providers.InstalledToolE("hdc")
			if harmonyToolErr != nil {
				return "", harmonyToolErr
			}
			manager = harmony.New(harmonyTool, nil)
		default:
			return "", providers.RejectApp(errors.New("APP_MANAGEMENT_UNSUPPORTED"))
		}
		if s.Retire != nil {
			if s.Retire.Kind == "harmony-install-source" {
				retirer, ok := manager.(providers.AppInstallationRecovery)
				if !ok || s.Retire.Installation == nil || s.Retire.SourceID != s.Retire.Installation.SourceID {
					return "", providers.RejectApp(errors.New("APP_INSTALLATION_RETIREMENT_UNBOUND"))
				}
				inspection, err := retirer.RetireAppInstallation(ctx, s.Device, s.Request, *s.Retire.Installation, c)
				if err != nil {
					return "", err
				}
				if !inspection.ProducerClosed || !inspection.MaterialClosed || inspection.Proof == "" {
					return "", errors.New("APP_INSTALLATION_CLOSURE_UNCONFIRMED")
				}
				return inspection.Proof, nil
			}

			retirer, ok := manager.(providers.AppTransactionManager)
			if !ok || s.Retire.Kind != "android-package-installer" || s.Retire.SourceID == "" {
				return "", providers.RejectApp(errors.New("APP_TRANSACTION_RETIREMENT_UNSUPPORTED"))
			}
			return retirer.RetireAppTransaction(ctx, s.Device, s.Request, s.Retire.Transaction, c)
		}
		return manager.ExecuteApp(ctx, s.Device, s.Request, c)
	})
}
