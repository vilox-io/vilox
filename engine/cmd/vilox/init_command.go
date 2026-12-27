package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

const initAppID = "com.example.app"

const initConfigTemplate = `import { defineConfig } from '@vilox/test';

// 把三端的 App ID 换成被测 App 的包名或 Bundle ID。
export default defineConfig({
  app: {
    android: { id: '` + initAppID + `' },
    ios: { id: '` + initAppID + `' },
    harmony: { id: '` + initAppID + `', abilityName: 'EntryAbility' },
  },
});
`

const initCaseTemplate = `import { expect, test } from '@vilox/test';

// 最小用例：启动 App，读取当前界面，断言一个文本。
// 把 '示例文本' 换成被测 App 首屏上真实存在的文本。
test('启动并看到首屏文本', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('示例文本'), '首屏文本').toBeVisible();
});
`

func initCommand(launch runtimecontrol.Launch, args []string) int {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			fmt.Fprintln(os.Stdout, "vilox init [dir]\n  Create vilox.config.ts and cases/example.vilox.ts, then register the workspace when the Engine is running.")
			return 0
		}
	}
	if len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-") {
		return usageError("vilox init [dir]")
	}
	dir := "."
	if len(args) == 1 {
		dir = args[0]
	}
	rootPath, err := filepath.Abs(dir)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 1
	}
	configPath := filepath.Join(rootPath, "vilox.config.ts")
	casePath := filepath.Join(rootPath, "cases", "example.vilox.ts")
	for _, path := range []string{configPath, casePath} {
		if _, err := os.Lstat(path); err == nil {
			writeCLIError(os.Stderr, errors.New("WORKSPACE_ALREADY_INITIALIZED: "+path+" already exists"))
			return 1
		} else if !os.IsNotExist(err) {
			writeCLIError(os.Stderr, err)
			return 1
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	connectCtx, cancelConnect := context.WithTimeout(ctx, 10*time.Second)
	c, connectErr := connectEngineContext(connectCtx, launch, false)
	cancelConnect()
	if c != nil {
		defer c.HTTP.CloseIdleConnections()
	}
	if errors.Is(connectErr, runtimecontrol.ErrStateMismatch) {
		writeCLIError(os.Stderr, connectErr)
		return cliErrorExit(connectErr)
	}
	if err := os.MkdirAll(filepath.Join(rootPath, "cases"), 0755); err != nil {
		writeCLIError(os.Stderr, err)
		return 1
	}
	if err := writeNewFile(configPath, initConfigTemplate); err != nil {
		writeCLIError(os.Stderr, err)
		return 1
	}
	if err := writeNewFile(casePath, initCaseTemplate); err != nil {
		writeCLIError(os.Stderr, err)
		return 1
	}
	result := map[string]any{
		"root":  rootPath,
		"files": []string{"vilox.config.ts", filepath.Join("cases", "example.vilox.ts")},
	}
	if connectErr != nil {
		command := "vilox"
		if launch.StateExplicit {
			command += " --state " + shellQuote(launch.State)
		}
		if launch.ExplicitSocket() {
			command += " --socket " + shellQuote(launch.Socket)
		}
		result["next"] = command + " engine start && " + command + " workspace create --root " + shellQuote(rootPath) + " --name " + shellQuote(filepath.Base(rootPath))
		_ = json.NewEncoder(os.Stdout).Encode(result)
		return 0
	}
	callCtx, cancelCall := context.WithTimeout(ctx, 30*time.Second)
	workspace, err := c.Call(callCtx, "workspace.create", "", map[string]any{
		"root": rootPath,
		"name": filepath.Base(rootPath),
		"apps": map[string]any{"android": initAppID, "ios": initAppID, "harmony": initAppID},
	})
	cancelCall()
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 1
	}
	result["workspace"] = json.RawMessage(workspace)
	_ = json.NewEncoder(os.Stdout).Encode(result)
	return 0
}

func writeNewFile(path, content string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(content)
	return errors.Join(writeErr, file.Close())
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
