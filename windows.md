# Windows support for qbee-agent: specification

**Status:** draft for review. The split (phase 0 of section 17) is implemented as far as the build needs it; section 5.6 records what is in place.
**Baseline:** `main` in December 2026 (Go 1.27, `golang.org/x/sys` v0.49.0). Line numbers refer to this baseline.

This document specifies how qbee-agent runs on Windows: what it does, where the code goes and how it is tested.
It is written for the engineers who implement and review the work.
It assumes familiarity with the code base and none with the investigation that preceded it.

The key words MUST, SHOULD and MAY are used as in RFC 2119.
Statements marked **(verified)** were confirmed by a prototype; Appendix B lists what was and was not verified.
Everything else is design.

## Contents

1. [Goals and constraints](#1-goals-and-constraints)
2. [Supported platforms](#2-supported-platforms)
3. [Defaults that need confirmation](#3-defaults-that-need-confirmation)
4. [Feature coverage](#4-feature-coverage)
5. [Code organisation](#5-code-organisation)
6. [Directories and access control](#6-directories-and-access-control)
7. [Service, command line and logging](#7-service-command-line-and-logging)
8. [TPM](#8-tpm)
9. [Running commands](#9-running-commands)
10. [File manager](#10-file-manager)
11. [Inventory](#11-inventory)
12. [Metrics](#12-metrics)
13. [Remote access](#13-remote-access)
14. [Configuration bundles](#14-configuration-bundles)
15. [Build, release and self-update](#15-build-release-and-self-update)
16. [Testing and CI](#16-testing-and-ci)
17. [Delivery phases](#17-delivery-phases)
18. [Known limitations](#18-known-limitations)
- [Appendix A. Reference sequences](#appendix-a-reference-sequences)
- [Appendix B. Verification record](#appendix-b-verification-record)

## 1. Goals and constraints

1. **Coverage.** The agent runs on Windows as a service and supports as much of the Linux feature set as the operating system allows. Section 4 lists the coverage per feature. One feature is left out by decision: the TPM-sealed device key (section 8).
2. **No new Go modules.** `go.mod` and `go.sum` gain no direct or indirect requirement. Windows APIs are reached through `golang.org/x/sys/windows`, which is already required, and through DLLs that ship with Windows.
3. **Nothing to install on the device.** The agent relies only on components present in every supported Windows version: Windows PowerShell 5.1, Windows Installer and the pseudo-console API. Optional software (Docker, OpenSSH Server) is detected at run time, as Docker is on Linux today.
4. **Linux is unchanged.** The Linux binary behaves exactly as before. The existing Linux tests are not edited: section 16.2 lists the only changes to test files, which are added build constraints, two tests moved as they are into a Linux-only file, and one skip in the Docker test runner.
5. **Smallest change to existing files.** Existing code is moved, not rewritten. Section 5 states the rules and lists every existing file that changes.
6. **Testable on both systems.** Every behaviour in this document is covered by a test that runs on a GitHub-hosted runner. Shared behaviour is covered by one test body that runs on Linux and Windows.

Out of scope: Windows Update management, domain and Entra ID accounts, 32-bit Windows, Windows Subsystem for Linux, and any change to the device hub or its user interface (section 18 lists what the hub should be checked for).

## 2. Supported platforms

| | |
|---|---|
| Client | Windows 10 version 1809 (build 17763) and later, Windows 11, including IoT Enterprise editions |
| Server | Windows Server 2019, 2022 and 2025 |
| Architectures | amd64 and arm64 |
| Build | `CGO_ENABLED=0`, as on Linux |

Build 17763 is the first with the pseudo-console API that the remote console needs. Go itself has required Windows 10 or Server 2016 since version 1.21.

## 3. Defaults that need confirmation

The specification assumes the following. Each is a product decision that has not been confirmed. Changing one affects only the sections named.

| # | Default | Reason | Sections |
|---|---|---|---|
| D1 | Configuration in `%ProgramData%\qbee\config`, state in `%ProgramData%\qbee\state`, binary in `%ProgramFiles%\qbee` | Windows convention: Program Files holds read-only binaries, ProgramData holds machine-wide data | 6.1 |
| D2 | Minimum version Windows 10 1809 / Server 2019 | Pseudo-console API | 2, 13 |
| D4 | The firewall bundle accepts rule lists that are all ACCEPT or all DROP/REJECT, and rejects mixed lists | Windows Firewall has no rule order and block rules always win | 14.6 |
| D5 | Software is installed from `.msi` files only; installs by package name and "upgrade all" report "not supported" | Windows has no built-in package repository that works from the LocalSystem account | 14.3, 14.4 |
| D6 | The shell is always Windows PowerShell 5.1, also when PowerShell 7 is installed | A script must behave the same on every device | 9.1, 13.1 |
| D7 | SSH keys of accounts in the Administrators group are written to the shared `administrators_authorized_keys` file | This is where the default OpenSSH Server configuration reads them | 14.5 |
| D8 | A service stop waits up to one hour for a running configuration; a system shutdown waits 150 seconds | One hour matches `TimeoutStopSec=3600` in the systemd unit; Windows allows 180 seconds before shutdown | 7.2 |

There is no D3. It concerned the TPM, which is not supported on Windows (section 8); the other numbers were kept.

## 4. Feature coverage

| Area | Windows mechanism | Coverage | Section |
|---|---|---|---|
| Bootstrap, check-in, settings, reports, parameters, metrics monitor, connectivity watchdog | existing Go code | Full | |
| Running as a service | `x/sys/windows/svc`, installed by `qbee-agent service install` | Full | 7 |
| TPM-sealed device key | none | Not supported, by decision | 8 |
| Commands, pre-conditions, after-commands | Windows PowerShell 5.1 inside a job object | Full; scripts are PowerShell, not sh | 9 |
| File distribution, templates | existing file manager | Full; Unix owner and mode are not applied | 10 |
| System inventory | `RtlGetVersion`, registry, `GetComputerNameEx`, `net.Interfaces` | Full; ARM-specific CPU fields stay empty | 11.1 |
| Process, port and user inventory | `NtQuerySystemInformation`, `GetExtendedTcpTable`/`UdpTable`, `NetUserEnum` | Full | 11.2 to 11.4 |
| Software inventory | registry Uninstall keys | Full; no "update available" data | 11.5 |
| Metrics: CPU, memory, disks, network | `GetSystemTimes`, `GlobalMemoryStatusEx`, `GetDiskFreeSpaceEx`, `GetIfEntry2Ex` | Full | 12 |
| Metrics: load average, temperature | none | Not reported | 12 |
| Remote console | pseudo-console (ConPTY) | Full | 13.1 |
| Port forwarding, file transfer | `go.qbee.io/transport`, unchanged | Expected full; to be confirmed by tests | 13.2 |
| Process watch | process list and PowerShell | Full | 14.2 |
| Software management | `.msi` through Windows Installer | Full for `.msi` files | 14.3 |
| Package management | none | Reboot handling only | 14.4 |
| Users, SSH keys | local accounts; OpenSSH key files | Full | 14.5 |
| Password bundle | none | Not supported | 14.5 |
| Firewall | Windows Firewall | Partial | 14.6 |
| Docker containers, Docker Compose | docker CLI | Expected full when Docker is installed; to be confirmed by tests | 14.7 |
| Podman, RAUC | none | Not supported | 14.7 |
| Reboot | `shutdown.exe` | Full | 14.8 |
| Unprivileged mode with elevation command | none | Not supported | 6.3 |
| Agent self-update | Windows Installer | Requirements only; needs a design spike | 15.3 |

## 5. Code organisation

### 5.1 Rules

- **R1. Per-OS files, same package.** Code that differs between the systems lives in sibling files `x_linux.go` and `x_windows.go` next to the shared `x.go`. Both carry an explicit build line (`//go:build linux`, `//go:build windows`), as the existing `_linux.go` files do. The `unix` build tag and `_unix.go` names are not used: Go does not treat `_unix` as a file-name constraint, and the agent supports exactly two systems.
- **R2. Shared things stay shared.** Types, constants, JSON shapes and logic that does not depend on the system stay in the untagged file. A type is declared once. The only exception is a type whose fields are system handles (`remoteaccess.Console`).
- **R3. Same name, same signature.** A per-OS function has the same name and signature in both files, and shared code calls it unconditionally. Shared code does not switch on `runtime.GOOS`. The one exception is the skip in the Docker test runner (16.2), which is test support code.
- **R4. Moves are verbatim.** Moving a block into a `_linux.go` file changes nothing in it. A commit that moves code does not also edit it, so the move can be reviewed mechanically.
- **R5. No new layers.** No interface, registry or package is introduced to abstract the operating system. The one new package is `app/utils/winapi` (section 5.4), the Windows counterpart of the existing `app/inventory/linux`.
- **R6. Unsupported means an error, not silence.** An operation that Windows cannot perform returns `fmt.Errorf("<feature> is not supported on Windows: %w", errors.ErrUnsupported)`. Bundles report it with `ReportError` like any other failure.
- **R7. Every per-OS function exists on Windows from the first change.** Where the real implementation arrives in a later phase, the Windows file returns the R6 error. `GOOS=windows go build ./...` therefore passes from phase 0 on.

### 5.2 Changes to existing files

This is the complete list of existing files that change. Type-checking the baseline for Windows reports 78 errors; each of them is resolved by one of these rows or by a test change in section 16.2. "Moved" means moved verbatim to the named file under R4. The list describes the finished work; section 5.6 says which part of it the split already contains.

| Existing file | Change |
|---|---|
| `main.go` | `defaultUmask` and the `init` that calls `syscall.Umask` are moved to `main_linux.go`; in `main`, `cmd.Main.Execute(os.Args[1:], nil)` becomes `run(os.Args[1:])`, which is that same call on Linux and section 7.2 on Windows |
| `app/cmd/main.go` | `defaultConfigDir` and `defaultStateDir` are moved to `paths_linux.go`; `paths_windows.go` defines them per section 6.1 |
| `app/agent/agent.go` | line 96: `signal.Notify(stopSignalCh, os.Interrupt, syscall.SIGTERM)` becomes `notifyStopSignal(stopSignalCh)`; line 100: `signal.Notify(updateSignalCh, syscall.SIGUSR1)` becomes `notifyUpdateSignal(updateSignalCh)`; `NewWithoutCredentials` calls `checkTPMSupport(cfg)` after `prepareDirectories` (section 8) |
| `app/agent/tpm.go` | renamed `tpm_linux.go` and given `//go:build linux`; its code does not change (section 8) |
| `app/agent/directories.go` | `prepareDirectories` first calls `protectAgentDirectories(cfgDirectory, stateDirectory)`; the mode check in `createDirectory` becomes `checkDirectoryPermissions(path, stats)` |
| `app/utils/commands.go` | `NewCommand` is moved to `commands_linux.go`, and `commands_windows.go` has its own; all but two of its lines are specific to the system. In `RunCommandOutput`, `command.Output()` becomes `commandOutput(command)` (section 9.3); `GenerateServiceCommand`, `generateSystemctlCommand`, `RebootCommand` and their constants are moved to `commands_linux.go` |
| `app/configuration/command_linux.go` | renamed `command.go` and made shared, with three edits. The command is built with `utils.NewCommand(ctx, argv)`, where `argv` comes from `shellCommand(command)`, in place of `exec.CommandContext` and the lines that set `SysProcAttr`, `Cancel` and `Dir`. `cmd.Run()` becomes `utils.ExecuteCommand(cmd)`. In `waitForSubprocesses`, `syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)` becomes `cmd.Cancel()`, inside the existing `cmd.Process != nil` check. `supportedShells` and `getShell` are moved to `shell_linux.go`. Section 9.3 explains why none of this changes Linux |
| `app/configuration/conditions.go` | builds its command from `shellCommand(condition)` and runs it with `utils.ExecuteCommand` in place of `checkCmd.Run()` |
| `app/configuration/bundle_process_watch.go` | `linux.ListRunningProcessesNames(ctx)` becomes `runningProcessCommands(ctx)`; the command is built from `shellCommand(...)`; the import of `app/inventory/linux` goes away |
| `app/configuration/lock.go` | the local list `tmpfsDirs` in `lockFilePath` becomes a package variable, defined in `lock_linux.go` with today's two entries and empty in `lock_windows.go` (section 6.1) |
| `app/configuration/file_manager.go` | section 10.2: three functions are moved, six system calls go through new helpers, and there are four cross-platform edits |
| `app/configuration/bundle_users.go` | `AddUser`, `RemoveUser` and the two command constants are moved to `bundle_users_linux.go` |
| `app/configuration/bundle_password.go` | `Execute` is moved to `bundle_password_linux.go` |
| `app/configuration/bundle_firewall.go` | `FirewallChain.execute` is moved to `bundle_firewall_linux.go`; types and rendering stay |
| `app/configuration/bundle_sshkeys.go` | the key file path comes from `authorizedKeysPath(user)`; keys are grouped by target file before writing (section 14.5) |
| `app/inventory/system_linux.go` | `CollectSystemInventory`, `gatherNetworkInfo` and `canonify` with its regular expression are moved to the shared `system.go`. In `CollectSystemInventory` the four Linux parse calls are replaced by one call to `collectPlatformInfo(ctx)`, which `system_linux.go` implements with those same four calls |
| `app/metrics/cpu.go`, `memory.go`, `filesystem.go`, `loadavg.go`, `network.go`, `temperature.go` | the `Collect*` function and its private helpers are moved to `<name>_linux.go`; value types, `Delta` and `totalTime` stay |
| `app/remoteaccess/console.go` | `Console`, `Close`, `Resize`, `NewConsole`, `getDefaultShell` and `getCurrentUserShell` are moved to `console_linux.go`; in `HandleConsole`, `errors.Is(err, syscall.EIO)` becomes `isConsoleClosed(err)` |
| `app/software/package_manager.go` | the `PackageManagers` map literal is moved to `package_managers_linux.go`; `package_managers_windows.go` defines it with the MSI package manager |
| `app/software/package_manager_deb.go`, `_rpm.go`, `_opkg.go` | gain `//go:build linux` |
| `app/utils/runner/runner.go` | `NewWithImage` begins with `if runtime.GOOS != "linux" { t.Skip(...) }` |
| `.github/workflows/pr-test.yml`, `.goreleaser.yaml`, `Makefile` | sections 15 and 16 |
| new `.gitattributes` | `* text=auto eol=lf`, so that test fixtures are byte-identical in a Windows checkout |

Test files change only as section 16.2 describes.

### 5.3 Per-OS functions

Each function below exists in a `_linux.go` and a `_windows.go` file of the package. The Linux column describes today's behaviour, which must not change.

**package `main`**

| Function | Linux | Windows |
|---|---|---|
| `run(args []string) error` | `cmd.Main.Execute(args, nil)` | the same call, run under the service handler when the process is a service (7.2) |

**`app/agent`**

| Function | Linux | Windows |
|---|---|---|
| `notifyStopSignal(ch chan<- os.Signal)` | `signal.Notify(ch, os.Interrupt, syscall.SIGTERM)` | the same call, for Ctrl+C in a console; it also registers `ch` with the service handler (7.2) |
| `notifyUpdateSignal(ch chan<- os.Signal)` | `signal.Notify(ch, syscall.SIGUSR1)` | registers `ch` with the service handler (7.2) |
| `checkTPMSupport(cfg *Config) error` | returns nil | the R6 error when `cfg.TPMDevice` is not empty (8) |
| `(*Agent) SealSecret`, `(*Agent) UnsealSecret` | existing, in the renamed `tpm_linux.go` | return the R6 error (8) |
| `protectAgentDirectories(dirs ...string) error` | returns nil | section 6.2 |
| `checkDirectoryPermissions(path string, info fs.FileInfo) error` | the existing mode check and `chmod` | returns nil |

`service_windows.go` also exports `RunService`, which only `main_windows.go` calls.

**`app/utils`**

| Function | Linux | Windows |
|---|---|---|
| `NewCommand(ctx context.Context, cmd []string) *exec.Cmd` | existing: `Setpgid`, `Pdeathsig: SIGINT`, `Dir = "/"`, `Cancel` kills the process group, `WaitDelay` of one second | new process group, `Dir` is the root of the system drive, the same `WaitDelay` |
| `ExecuteCommand(cmd *exec.Cmd) error` | `cmd.Run()` | section 9.3 |
| `commandOutput(cmd *exec.Cmd) ([]byte, error)` | `cmd.Output()` | the same contract on top of `ExecuteCommand` (9.3) |
| `GenerateServiceCommand(ctx, serviceName, command string) ([]string, error)` | existing | section 7.4 |
| `RebootCommand() ([]string, error)` | existing | section 14.8 |

`commands_windows.go` also exports `TerminateRunningCommands`, which only the service handler calls (7.2).

**`app/configuration`**

| Function | Linux | Windows |
|---|---|---|
| `shellCommand(script string) ([]string, error)` | `{getShell(), "-c", script}`; today's "no supported shell found" error when there is none | section 9.1 |
| `runningProcessCommands(ctx context.Context) (map[string]string, error)` | `linux.ListRunningProcessesNames(ctx)` | PID to command line (11.2) |
| `tmpfsDirs` (variable) | `/run`, `/var/run` | empty (6.1) |
| file manager helpers | section 10.2 | section 10.2 |
| `authorizedKeysPath(user *inventory.User) (string, error)` | `<home>/.ssh/authorized_keys` | section 14.5 |
| `secureAuthorizedKeysFile(path string) error` | returns nil | section 14.5 |
| `(UsersBundle) AddUser`, `RemoveUser` | moved | section 14.5 |
| `(PasswordBundle) Execute` | moved | reports "not supported" |
| `(FirewallChain) execute` | moved | section 14.6 |

**`app/inventory`**

| Function | Linux | Windows |
|---|---|---|
| `systemClass`, `systemOS` (constants) | `"linux"` | `"windows"` |
| `(*SystemInfo) collectPlatformInfo(ctx context.Context) error` | `parseOSRelease`, `parseCPUInfo`, `parseUnameSyscall`, `parseSysinfoSyscall` | section 11.1 |
| `(*SystemInfo) getDefaultNetworkInterface(ctx context.Context) (string, error)` | existing | section 11.1 |
| `CollectProcessesInventory`, `CollectPortsInventory`, `CollectUsersInventory` | existing | sections 11.2 to 11.4 |

`PasswdFilePath`, `ShadowFilePath` and the password algorithm constants stay in `users_linux.go`; after the moves in 5.2 no shared code refers to them.

**`app/metrics`**

`CollectCPU`, `CollectMemory`, `CollectFilesystem`, `CollectLoadAverage`, `CollectNetwork`, `CollectTemperature`: Linux moved, Windows per section 12. The collector table in `service.go` is unchanged.

**`app/remoteaccess`**

| Item | Linux | Windows |
|---|---|---|
| `type Console`, `NewConsole`, `(*Console).Close`, `(*Console).Resize`, `getCurrentUserShell` | moved | section 13.1 |
| `isConsoleClosed(err error) bool` | `errors.Is(err, syscall.EIO)` | true for `io.EOF`, `os.ErrClosed` and `windows.ERROR_BROKEN_PIPE` |

On both systems `Console` keeps the fields `id string` and `pty`, because shared code reads them; on Windows `pty` is an `io.ReadWriteCloser`.

**`app/software`**

`PackageManagers` is defined per system. The `init` in `package_manager.go` that selects `DefaultPackageManager` is unchanged.

### 5.4 Windows API rules

- **W1.** Windows APIs are called through `golang.org/x/sys/windows` where it has a wrapper. Other functions are called through `windows.NewLazySystemDLL`, which loads only from the system directory. `syscall.NewLazyDLL` and `LoadLibrary` by bare name MUST NOT be used.
- **W2.** Wrappers shared by more than one package live in `app/utils/winapi`; all of its files carry `//go:build windows`. It holds the process snapshot, the security helpers of section 6.2, system tool paths and the system queries of sections 11 and 12.
- **W3.** Programs that are part of Windows are started by absolute path, built from `windows.GetSystemDirectory()`: `powershell.exe` (under `WindowsPowerShell\v1.0`), `msiexec.exe`, `shutdown.exe`. The agent runs as LocalSystem and MUST NOT resolve these through `PATH`.
- **W4.** A buffer passed to an `Nt*` function MUST be 8-byte aligned. Back it with a `[]uint64`; a `[]byte` that the compiler places on the stack fails with `STATUS_DATATYPE_MISALIGNMENT` **(verified)**.
- **W5.** Values that come from a configuration (user names, paths, ports, addresses) MUST NOT be interpolated into a PowerShell script. They are passed to APIs or as separate program arguments. Where a script is unavoidable (14.6), each value is first validated against a strict pattern.

### 5.5 New files

File names are suggestions; the rules of 5.1 are not.

| Package | Linux half of a split | Windows |
|---|---|---|
| `main` | `main_linux.go` | `main_windows.go` |
| `app/cmd` | `paths_linux.go` | `paths_windows.go`, `service_windows.go` |
| `app/agent` | `signals_linux.go`, `directories_linux.go`; `tpm_linux.go` is the renamed `tpm.go` | `signals_windows.go`, `directories_windows.go`, `tpm_windows.go`, `service_windows.go` |
| `app/utils` | `commands_linux.go` | `commands_windows.go` |
| `app/utils/winapi` | | new package |
| `app/utils/runner` | | `host.go` (16.4), without a build constraint |
| `app/configuration` | `shell_linux.go`, `lock_linux.go`, `processes_linux.go`, `file_manager_linux.go`, `bundle_users_linux.go`, `bundle_password_linux.go`, `bundle_firewall_linux.go`, `bundle_sshkeys_linux.go` | the same names with `_windows` |
| `app/inventory` | the existing `_linux.go` files | `system_windows.go`, `processes_windows.go`, `ports_windows.go`, `users_windows.go` |
| `app/metrics` | `cpu_linux.go`, `memory_linux.go`, `filesystem_linux.go`, `loadavg_linux.go`, `network_linux.go`, `temperature_linux.go` | the same names with `_windows` |
| `app/remoteaccess` | `console_linux.go` | `console_windows.go` |
| `app/software` | `package_managers_linux.go` | `package_managers_windows.go`, `package_manager_msi_windows.go` |

### 5.6 Status of the split

The split is in place as the smallest change that makes the agent compile for Windows. It consists of verbatim moves (R4), build lines, Windows files that return the R6 error and two substituted calls: `notifyUpdateSignal` in `agent.go` and `runningProcessCommands` in `bundle_process_watch.go`. Apart from import lists, no other line that Linux compiles was edited. A row of 5.2 is therefore done only as far as the build needs it; the rest of the row arrives with the phase that implements its section.

| Row of 5.2 | In place | Still to come |
|---|---|---|
| `main.go` | the umask code is in `main_linux.go` | `run` (7.2) |
| `app/agent/agent.go` | `notifyUpdateSignal`, which does nothing on Windows yet | `notifyStopSignal`, `checkTPMSupport` |
| `app/agent/tpm.go` | complete; `SealSecret` and `UnsealSecret` return the R6 error on Windows | |
| `app/utils/commands.go` | `NewCommand` is per system; the Windows one sets only `WaitDelay` | process trees (9.3), `commandOutput`, the move of the service and reboot helpers |
| `app/configuration/command_linux.go` | unchanged; `command_windows.go` holds a `getShell` that finds no shell and a `RunCommand` that returns the R6 error | the whole row |
| `app/configuration/bundle_process_watch.go` | `runningProcessCommands`, which returns the R6 error on Windows | `shellCommand` |
| `app/configuration/file_manager.go` | the six functions that call `unix` are in `file_manager_linux.go`, whole: `installPartialDownload`, `createFile`, `writeFileAnchored`, `determineFileCreateData`, `diskSpaceAvailable` and `verifyOwnedByAgent`; on Windows each returns the R6 error | section 10.2, see below |
| `app/configuration/bundle_password.go` | complete | |
| `app/inventory/system_linux.go` | unchanged; `system_windows.go`, `processes_windows.go`, `ports_windows.go` and `users_windows.go` return the R6 error | the whole row; section 11 |
| `app/metrics` | complete; the six collectors return the R6 error on Windows | section 12 |
| `app/remoteaccess/console.go` | `NewConsole`, `getDefaultShell` and `getCurrentUserShell` are in `console_linux.go`; `NewConsole` returns the R6 error on Windows | the move of `Console`, `Close` and `Resize`; `isConsoleClosed` |
| `app/software` | complete; `PackageManagers` is empty on Windows | the MSI package manager (14.3) |

Not started, because these files compile for Windows as they are: `app/cmd/main.go`, `app/agent/directories.go`, `conditions.go`, `lock.go`, `bundle_users.go`, `bundle_firewall.go`, `bundle_sshkeys.go`, `app/utils/runner/runner.go`, the workflow, `.goreleaser.yaml`, the `Makefile` and `.gitattributes`. Gate 1 (16.1) is among them, so nothing in CI keeps the Windows build from breaking yet.

The split parks four file manager functions in `file_manager_linux.go` that section 10.2 keeps shared: `installPartialDownload`, `createFile`, `writeFileAnchored` and `determineFileCreateData`. The helpers of 10.2 would have been an edit of Linux code, which the split leaves out. The phase that implements section 10 moves the four functions back to `file_manager.go` when it introduces the helpers.

Test files changed as section 16.2 describes. The same 216 test functions compile for Linux as before the split, and 151 of them now compile for Windows. Run one by one on a Windows 11 machine without Docker, 67 of the 151 pass and 2 skip themselves. 64 need the Docker runner. The other 18 reach a Windows stub or assume Linux: six in `app/metrics`; two in `app/agent` and three in `app/configuration` that need metrics; two console tests; two `CheckCondition` tests; `TestCommandTimeout`; `Test_Compose_upCommand`, which expects `/` as the path separator; and `Test_resolveParameters`, which uses `software.DefaultPackageManager`, nil as long as Windows has no package manager.

## 6. Directories and access control

### 6.1 Default locations

| Purpose | Default | Override |
|---|---|---|
| Configuration (`qbee-agent.json`, `ppkeys\`) | `%ProgramData%\qbee\config` | `-c` |
| State (cache, reports buffer, lock file) | `%ProgramData%\qbee\state` | `-s` |
| Log, when running as a service | `%ProgramData%\qbee\log\qbee-agent.log` | none |
| Binary | `%ProgramFiles%\qbee\qbee-agent.exe` | wherever it is installed |

`%ProgramData%` is resolved with `windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)`, not from the environment.

The configuration lock file is always in the application directory below the state directory. `lockFilePath` prefers `/run` and `/var/run`, which Windows resolves to `C:\run` and `C:\var\run`. By default any signed-in user may create folders in `C:\` **(verified)**, and could then block configuration runs with a lock file of their own. The list of candidate directories is therefore empty on Windows (5.2).

### 6.2 Protection of the agent's directories

On Linux the agent relies on `umask 0077` and on `0700`/`0600` modes. Neither exists on Windows: Go reports every directory as `0777` and `Chmod` only toggles the read-only attribute **(verified)**. Without further action the agent's data would be exposed, because `%ProgramData%` lets ordinary users read new subdirectories and create files in them. Its default ACL is `(A;OICI;0x1200a9;;;BU)(A;CI;DCLCRPCR;;;BU)` **(verified)**.

`protectAgentDirectories` therefore applies these rules to every base directory the agent uses (configuration, state and, in service mode, log), and to `%ProgramData%\qbee` when one of them lies below it:

1. **A missing directory is created protected.** It is created with `CreateDirectory` and a security descriptor in the same call, so it never exists unprotected. The descriptor is `O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)`: owned by Administrators, full control for LocalSystem and Administrators, inherited by children, nothing inherited from the parent **(verified)**. Setting that owner needs an elevated token; without one the creation fails, and the error says that the command must be run elevated.
2. **An existing directory is checked, never repaired.** Its owner MUST be LocalSystem, Administrators or the account the agent runs as, and its DACL MUST grant access to no other principal. Otherwise the agent refuses to run and names the directory. A directory that another user created first, or could write to, may contain planted files; resetting its ACL would not remove them.
3. **The check precedes use.** It runs at the top of `prepareDirectories`, which is before the agent writes anything and before it acts on anything it read from these directories. In service mode the log directory is checked the same way before the log file is opened (7.3).

Files and subdirectories created below inherit the ACL **(verified)**. The `os.FileMode` arguments in existing code are left as they are; they have no effect on Windows.

Rule 2 accepts the agent's own account so that a directory made by the person or test that runs the agent, such as `t.TempDir()`, passes without elevation. For the service that account is LocalSystem, so nothing is relaxed.

### 6.3 Account and privileges

The service runs as LocalSystem, the counterpart of root. Commands that change the system (`bootstrap`, `service`, `config -r`, `start`) require an elevated prompt.

`elevation_command` is not supported. `ValidateElevationCommand` already rejects any program on Windows, because Go reports no execute bits there; no code change is needed.

## 7. Service, command line and logging

### 7.1 Installing the service

`qbee-agent service install` is the counterpart of the Linux package's post-install script. From an elevated prompt it:

1. creates or checks the directories (6.2);
2. copies `ca.cert` from the directory of the executable to `<configuration>\ppkeys\ca.cert`, replacing an existing one, as the Linux package does on every upgrade. Without a `ca.cert` beside the executable it changes nothing and prints a warning. `bootstrap` needs this certificate;
3. creates the service through `x/sys/windows/svc/mgr`, or updates an existing one to the values below;
4. starts the service if the device is bootstrapped, which means that the configuration file exists, and otherwise prints the bootstrap instruction.

| Property | Value |
|---|---|
| Name and display name | `qbee-agent` |
| Description | `qbee.io device management agent` |
| Account | LocalSystem |
| Start type | automatic |
| Binary path | `"<path of the running executable>" -c "<configuration directory>" -s "<state directory>" start`, with the directories that `service install` itself was run with. `mgr.CreateService` quotes each part; a binary path built by hand MUST be quoted the same way |
| Recovery | restart after 5, 30 and 60 seconds, and every 60 seconds after that; the failure count resets after one day; recovery also applies when the service stops with a non-zero exit code (`SetRecoveryActionsOnNonCrashFailures(true)`). This is the counterpart of `Restart=on-failure` |

`qbee-agent service uninstall` stops the service, waits for it and deletes it; it does not remove directories.

The `service` sub-command is registered from an `init` in `app/cmd/service_windows.go` (`Main.SubCommands["service"] = ...`), so `app/cmd/main.go` needs no Windows-specific entry.

### 7.2 Running under the service control manager

systemd starts the agent as an ordinary process and controls it with signals. The Windows service control manager asks for more: a service process must connect to it within 30 seconds of starting, report its state and answer control requests.

The agent can take longer than that before its scheduler runs. When the configuration file holds a bootstrap key, `start` first bootstraps the device, and `agent.Bootstrap` retries without limit until the network is there and the device is approved. The connection is therefore made first, around the whole command, and the handler then talks to the agent as systemd does, by delivering signals.

`run(args)` in `main_windows.go` calls `svc.IsWindowsService()`.

- When it is false, `run` calls `cmd.Main.Execute(args, nil)`, exactly as on Linux. Ctrl+C reaches the existing `os.Interrupt` handling.
- When it is true, `run` redirects output (7.3) and calls `agent.RunService`, which passes a handler to `svc.Run("qbee-agent", ...)`. The handler runs `cmd.Main.Execute(args, nil)` in a goroutine. When `svc.Run` returns, `run` returns nil: the handler has already logged any error and reported the exit code.

The handler MUST NOT contain scheduling logic. It translates:

| Event | Action |
|---|---|
| start | report `StartPending`, then `Running`, accepting stop and pre-shutdown |
| `Stop` | report `StopPending`; send `os.Interrupt` on the channel that `agent.Run` registered through `notifyStopSignal`; wait up to one hour (D8) for the command to return |
| `PreShutdown` | the same, waiting at most 150 seconds (D8) |
| control code 128 | send on the channel registered through `notifyUpdateSignal`. This is the `SIGUSR1` equivalent: `sc control qbee-agent 128` |
| `Interrogate` | report the current status |
| the command returns nil | report `Stopped` with exit code 0. This is the path after a requested stop and after the agent has scheduled a reboot |
| the command returns an error | log it and report `Stopped`. For a missing configuration file the exit code is 0. For any other error the service-specific exit code is 1, and the recovery actions restart the service |

Further rules:

- **Not bootstrapped.** A missing configuration file means that the device is not bootstrapped; restarting cannot help, so the service stops quietly. This is the counterpart of `ConditionPathExists` in the systemd unit. The handler recognises the case with `errors.Is(err, fs.ErrNotExist)`; `LoadConfig` wraps the underlying error.
- **Sends never block.** Both channels have room for one value, and the handler skips a send that would block. If no stop channel is registered yet, for example while a bootstrap waits for approval, a stop request ends the service at once.
- **Progress.** While waiting, the handler reports `StopPending` with an increasing checkpoint every few seconds, so the service control manager does not consider the service hung.
- **Expiry.** When the wait expires, the handler calls `utils.TerminateRunningCommands()` (9.3), reports `Stopped` and lets the process exit. systemd does the same after `TimeoutStopSec`: it kills the agent, and the configuration run is cut off.
- **Crashes.** A panic ends the process without a `Stopped` report. The service control manager counts that as a failure and applies the recovery actions.
- **Testability.** The handler receives requests from a channel, writes statuses to a channel (`svc.Handler.Execute`) and gets the command as a function. It is unit-tested without installing a service (16.3).

### 7.3 Logging

In a console the agent logs to standard error, as today.

A service has no console. Whatever the process writes to standard output or standard error is lost: the log, the `Error:` line that `main` prints when a command fails, and the stack trace of a panic. In service mode `run` therefore opens `%ProgramData%\qbee\log\qbee-agent.log` before anything else, after the directory check of 6.2, and points four outputs at it:

- `log.SetOutput`, which covers everything written through `app/log`;
- `os.Stdout` and `os.Stderr`;
- the standard output and standard error handles of the process (`SetStdHandle`), which the Go runtime uses for panic traces.

A prototype captured all of them in the file, including the trace of a panic in a goroutine **(verified)**. `app/log` itself does not change.

The log is bounded. When the file exceeds 10 MiB it is renamed to `qbee-agent.log.1`, replacing the previous one, and a new file is started. Windows refuses to rename a file that is open through `os.OpenFile` **(verified)**, so a rotation closes the file, renames it, opens a new one and points the four outputs at it.

The Windows Event Log is not used in the first version; the service control manager already records service failures there.

### 7.4 Command line

All existing sub-commands exist on Windows with the same options.

- `bootstrap --tpm-device`: rejected (8).
- `bootstrap --elevation-command`: rejected (6.3).
- After `bootstrap`, the existing hint about starting the service comes from `GenerateServiceCommand`.

`GenerateServiceCommand(ctx, name, command)` on Windows supports `start` and `restart`. If no service called `name` exists it returns `nil, nil`, as the Linux version does for a unit that is not loaded. Otherwise it returns a PowerShell invocation of `Start-Service` or `Restart-Service -Force`; the service name is validated against `^[A-Za-z0-9_.\- ]{1,256}$` before it is placed in the command (W5). A restart of `qbee-agent` itself follows section 15.3.

## 8. TPM

The TPM-sealed device key is not supported on Windows. This is a decision, not a limit of Windows: removing the feature from the Linux agent is under consideration, so it is not ported.

The private key is stored as on a Linux device without a TPM: unsealed, in `ppkeys\qbee.key`. The access control of the configuration directory (6.2) is what protects it.

1. **No TPM code in the Windows build.** `app/agent/tpm.go` is renamed `tpm_linux.go`; its code does not change. The Windows build then imports no go-tpm package **(verified)**. `go.mod` does not change, because the Linux build still needs the modules.
2. **A configured TPM device is refused.** `NewWithoutCredentials` calls `checkTPMSupport(cfg)` after `prepareDirectories`. On Windows it returns the R6 error when `tpm_device` is set; on Linux it returns nil. `bootstrap --tpm-device` therefore fails before a key is generated or anything is sent to the device hub, and an agent whose configuration file names a TPM device does not start.
3. **A sealed key is refused.** Shared code in `credentials.go` calls `SealSecret` and `UnsealSecret`, so `tpm_windows.go` defines both; they return the R6 error. A key file with the `SEALED PRIVATE KEY` header therefore fails to load. `SealSecret` cannot be reached after rule 2.
4. **`tpm_enabled` stays false.** An agent that runs has passed rule 2, so the system inventory it sends carries `tpm_enabled: false`.

Rule 3 alone would not be enough. `bootstrap` reuses an existing key file, and for an unsealed key it never looks at the TPM setting. Without rule 2, bootstrapping a device again with `--tpm-device` would succeed, store the setting and report `tpm_enabled: true` for a key that is not sealed. Linux behaves like that today; this specification does not change it.

If TPM support is wanted on Windows later, `tpm.go` MUST NOT simply be made to compile there. It calls `client.StorageRootKeyECC`, which persists a new key at handle `0x81000002` and first evicts whatever is there if it does not match. On Windows the TPM is shared with BitLocker and Windows Hello. A prototype sealed and unsealed a secret with the storage key that Windows provisions at `0x81000001`, without creating anything **(verified)**.

## 9. Running commands

### 9.1 Shell invocation

`shellCommand(script)` on Windows returns this argument list:

```
<System32>\WindowsPowerShell\v1.0\powershell.exe
-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command
<prelude><script>
```

The prelude is `$ProgressPreference='SilentlyContinue';[Console]::OutputEncoding=New-Object System.Text.UTF8Encoding $false;`. It keeps progress records out of the output and makes the output UTF-8 regardless of the console code page.

- The prelude and script are one argument, passed through `os/exec` with Go's normal argument quoting. Multi-line scripts, nested quotes, here-strings, JSON and shell metacharacters arrive unchanged **(verified)**.
- `-EncodedCommand` MUST NOT be used: it writes errors to standard error as XML and failed for scripts above about 12,000 characters **(verified)**.
- `cmd.exe` MUST NOT be used: Go's quoting does not survive its parser **(verified)**.
- A script longer than 32,000 UTF-16 code units cannot be started, because the Windows command line is limited to 32,767. `shellCommand` returns an error that states the length and the limit.

### 9.2 Semantics

| Aspect | Behaviour |
|---|---|
| Success | exit code 0 |
| `exit N` in the script | the exit code is `N` **(verified)** |
| A cmdlet fails, or the command is unknown | exit code 1 **(verified)** |
| A native program exits non-zero | exit code 1, not the program's code, unless the script ends with `exit $LASTEXITCODE` **(verified)** |
| An expression evaluates to `$false` | exit code 0 **(verified)**; it is a value, not a status |
| Output | standard output and standard error combined, last 1 MiB (shared code, unchanged) |
| Working directory | root of the system drive |
| Environment | the agent's environment |
| Standard input | not connected |
| Cost | starting PowerShell takes about 300 ms **(verified)**; `cmd.exe` took 43 ms |

The three exit-code rows after `exit N` differ from sh and MUST be stated in the user documentation. A pre-condition written as `Test-Path C:\x` always passes; it has to be `if (Test-Path C:\x) { exit 0 } else { exit 1 }`. The agent does not rewrite scripts.

`CheckCondition` is unchanged apart from the edits in 5.2: an empty condition is true, otherwise exit code 0 is true.

### 9.3 Process trees: `ExecuteCommand`

On Linux a command's process group lets the agent kill everything the command started. On Windows a job object does. `utils.ExecuteCommand(cmd)` starts `cmd` and waits for it. `cmd` MUST come from `exec.CommandContext`, as every command of `utils.NewCommand` does. On Linux the function is `cmd.Run()`. On Windows:

1. It creates a job object with no limits.
2. It sets `cmd.Cancel` to terminate the job. `os/exec` calls `Cancel` when the context ends; shared code also calls it after the shell has exited, to kill background processes (`waitForSubprocesses`).
3. It starts the process suspended, assigns it to the job, then resumes it. No descendant can therefore exist outside the job. If assigning or resuming fails, it kills the process and returns the error; a suspended process is never left behind.
4. It waits for the process. While it waits, the job is on a list that `TerminateRunningCommands()` terminates (7.2).

Required properties:

- Terminating the job kills the shell and all descendants and closes their end of the output pipe at once **(verified)**.
- The job MUST NOT have `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`. A process that a successful command leaves running keeps running after the job handle is closed **(verified)**. Process watch depends on this.
- The job handle stays open until the command value is no longer used, so `Cancel` works after the direct child has exited.
- On Windows every command created by `utils.NewCommand` MUST be started through `ExecuteCommand`. There are three call sites. `RunCommand` in `command.go` and `CheckCondition` call it in place of `cmd.Run()`. `RunCommandOutput` calls `commandOutput(cmd)`, which on Windows collects standard output, keeps a bounded amount of standard error for the error message as `Output()` does, and calls `ExecuteCommand`.

Linux keeps its code path. `ExecuteCommand` and `commandOutput` are, on Linux, the calls they replace. In `command.go`, `utils.NewCommand` sets the same process group, parent-death signal, working directory and `Cancel` as the lines it replaces. It also sets `WaitDelay` to one second, which has no effect there: the command's output is an `*os.File`, so `os/exec` has no copy goroutines to wait for, and a cancelled command's process group has already been killed. The 13 tests in `command_linux_test.go` stay as they are and are the check.

Two differences from Linux follow:

- A process that calls `setsid` leaves the process group and survives a cancelled command. A Windows process cannot leave the job, so cancellation kills everything the command started.
- On Linux a command receives `SIGINT` when the agent dies (`Pdeathsig`). On Windows a command that is running when the agent crashes runs on to its end.

Appendix A.1 gives the verified sequence.

## 10. File manager

### 10.1 Paths

- A destination MUST be absolute by `filepath.IsAbs`: `C:\dir\file` or `C:/dir/file`. A path such as `/tmp/x` is not absolute on Windows and is rejected with the existing "absolute file path required" error.
- UNC paths (`\\server\share\...`) are rejected.
- A path that passes through a symbolic link, a junction or a volume mount point is rejected. The existing check in `openSubdirectoryAnchored` already does this, because Go reports a junction as an irregular file **(verified)**.
- A local source is written `file://C:/dir/file`; the existing code strips the prefix and opens the rest.

### 10.2 Changes in `file_manager.go`

Four edits are cross-platform and have no effect on Linux:

| Place | Today | Becomes |
|---|---|---|
| `downloadFile`, line 111 | `!strings.HasPrefix(dst, "/")` | `!filepath.IsAbs(dst)` |
| `openRootAnchor` | `os.OpenRoot(string(filepath.Separator))` | `os.OpenRoot(filepath.VolumeName(dirPath) + string(filepath.Separator))` |
| `pathComponents` | trims separators from the cleaned path | first removes `filepath.VolumeName(dirPath)` from the cleaned path |
| `resolveDestinationPath` | compares the last character with `os.PathSeparator` | `os.IsPathSeparator(destination[len(destination)-1])` |

The second and third are needed because `os.OpenRoot("\")` cannot reach `C:`; a lookup of `C:` inside it fails with "path escapes from parent" **(verified)**.

Three existing functions are moved to `file_manager_linux.go` and get a Windows implementation:

| Function | Windows behaviour |
|---|---|
| `diskSpaceAvailable` | `GetDiskFreeSpaceEx`, bytes available to the caller |
| `verifyOwnedByAgent` | reads the owner through the directory handle with `GetSecurityInfo` **(verified)**; it MUST equal the process token's default owner or its user |
| `syncRootDirectory` | returns nil; syncing a directory handle is denied **(verified)** |

Six system calls go through new helpers, which on Linux are the calls they replace:

| Helper | Replaces | Windows behaviour |
|---|---|---|
| `openNoFollow`, `openNonBlock` (constants) | `unix.O_NOFOLLOW`, `unix.O_NONBLOCK` | 0 |
| `chownFile(f *os.File, uid, gid int) error` | `f.Chown` | returns nil; `Chown` is unsupported **(verified)** |
| `chownRoot(dir *os.Root, uid, gid int) error` | `dir.Chown(".", uid, gid)` | returns nil |
| `pathOwner(path string) (uid, gid int, err error)` | `unix.Stat` in `determineFileCreateData` | `os.Stat` for the error, then `-1, -1` |
| `protectPartialDirectory(dir *os.Root) error` | `dir.Chmod(".", 0700)` | applies the protected DACL of section 6.2 |
| `renamePartialDownload(dstRoot, partialDir *os.Root, oldName, newName string) error` | the two `Open(".")` calls and `unix.Renameat` in `installPartialDownload` | `dstRoot.Rename(<partial directory name>\oldName, newName)`, then the ACL reset below |

### 10.3 Behaviour on Windows

- **Owner and mode are not applied.** A file takes the ACL that its directory passes on.
- **Staging.** The partial-download directory is protected like the agent's own directories, so other users cannot read or alter a download before it is verified.
- **Install.** `Root.Rename` works while the partial file is open, over an existing file, and over a file that another process has open for reading **(verified)**. A file moved out of the staging directory keeps the staging ACL **(verified)**, so after the rename the helper resets the file's DACL to an empty, unprotected one, which makes it inherit from the destination directory **(verified)**. The reset SHOULD use a handle opened relative to the destination directory with `WRITE_DAC` access; a handle from `os.OpenFile` lacks that right **(verified)**. Resetting by path is acceptable in the first version.
- **Files in use.** If the destination cannot be replaced because another program holds it without delete sharing (a running executable, for example), the run reports the error, keeps the partial download and tries again on the next run.
- **Residual difference.** On Linux the rename uses directory descriptors and resolves no name. On Windows the staging directory name is resolved inside the destination root at rename time. Someone who can write to the destination directory could swap the staging directory at that moment. The same person can replace the installed file afterwards, so this adds no capability.

## 11. Inventory

The collection loop in `app/agent/inventory.go` skips an inventory that fails with a permission error when the effective user ID is not 0. `os.Geteuid()` is -1 on Windows, so such an error skips that inventory there too instead of failing the run. No change is needed.

### 11.1 System

`CollectSystemInventory`, the cache, `gatherNetworkInfo` and the derived fields are shared. `collectPlatformInfo` fills the rest:

| Field | Windows value |
|---|---|
| `class`, `os` | `windows` |
| `arch` | `x86_64` on amd64, `aarch64` on arm64: the Linux vocabulary, so fleet-wide filters keep working |
| `ostype` | `windows_<arch>` (shared formula) |
| `release` | `<major>.<minor>.<build>` from `RtlGetVersion`, for example `10.0.26200` |
| `version` | the release plus the update revision (`UBR`) from the registry, for example `10.0.26200.10251` |
| `long_arch` | shared formula |
| `flavor` | `windows_10`, `windows_11`, or `windows_server_<year>` |
| `os_version` | `<ProductName> <DisplayVersion> (build <build>.<UBR>)`, for example `Windows 11 Pro 25H2 (build 26200.10251)` |
| `boot_time` | now minus `windows.DurationSinceBoot()`, in Unix seconds |
| `cpus` | `runtime.NumCPU()` (shared) |
| `cpu_hw` | `ProcessorNameString` from `HKLM\HARDWARE\DESCRIPTION\System\CentralProcessor\0` |
| `cpu_sn`, `cpu_rev` | empty |
| `host`, `uqhost` | `GetComputerNameEx(ComputerNameDnsHostname)` |
| `fqhost` | `GetComputerNameEx(ComputerNameDnsFullyQualified)`, or the host name |
| `interface` | from `getDefaultNetworkInterface` |
| `hardware_mac`, `interface_flags`, `ip_addresses`, `ipv4_first`, `ipv4`, `ipv6` | shared `gatherNetworkInfo` over `net.Interfaces()` |

Registry values come from `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`.

- **Windows 11.** `ProductName` still says "Windows 10" on Windows 11 **(verified)**. When `RtlGetVersion` reports a workstation with build 22000 or later, the flavor is `windows_11` and "Windows 10" in the product name is replaced with "Windows 11".
- **Server.** The year comes from the build: 17763 is 2019, 20348 is 2022, 26100 and later is 2025. An unknown build gives `windows_server`.
- **Default interface.** `getDefaultNetworkInterface` returns the name of the interface that carries the IPv4 default route, found with `GetBestInterfaceEx` and mapped through `net.InterfaceByIndex` **(verified)**. Without a default route it returns the first interface that is up and not a loopback.
- **Interface names** are the Windows names, such as `Ethernet` or `Wi-Fi`, used as they are.

### 11.2 Processes

Two snapshots from `NtQuerySystemInformation(SystemProcessInformation)` are taken one second apart, as on Linux.

| Field | Value |
|---|---|
| `pid` | process ID; PID 0 is skipped |
| `user` | account name from the process token; the domain is prefixed (`DOMAIN\name`) only when it is neither the computer name, `NT AUTHORITY` nor `BUILTIN`; empty when the token cannot be opened |
| `mem` | working set as a percentage of physical memory, two decimals |
| `cpu` | user plus kernel time consumed between the snapshots, as a percentage of the elapsed time, two decimals; 100 is one logical CPU, as on Linux |
| `cmdline` | `NtQueryInformationProcess(ProcessCommandLineInformation)`; the image name when that is denied |

A process that disappears between the snapshots is skipped. In an elevated session the command line was readable for 185 of 191 processes **(verified)**.

`runningProcessCommands` (process watch) uses one snapshot and returns the same command lines.

### 11.3 Ports

`GetExtendedTcpTable` with `TCP_TABLE_OWNER_PID_LISTENER` and `GetExtendedUdpTable` with `UDP_TABLE_OWNER_PID`, each for `AF_INET` and `AF_INET6` **(verified)**. Appendix A.5 gives the row layouts.

| Field | Value |
|---|---|
| `proto` | `tcp`, `tcp6`, `udp`, `udp6` |
| `socket` | `<address>:<port>`, formatted exactly as on Linux |
| `proc_info` | command line of the owning process, as in 11.2 |

### 11.4 Users

`NetUserEnum` at level 3 with `FILTER_NORMAL_ACCOUNT` lists local accounts **(verified)**. Domain accounts are not listed.

| Field | Value |
|---|---|
| `user` | account name |
| `uid` | relative identifier (RID), the last component of the SID |
| `gid` | primary group RID |
| `gecos` | full name |
| `home` | `ProfileImagePath` from `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\<SID>`; empty until the profile exists |
| `shell` | empty |
| `has_pwd` | `no` when the account has `UF_PASSWD_NOTREQD`, otherwise `yes` |
| `pwd_alg` | 0 |
| `pwd_age` | day number, counted from the Unix epoch, of the last password change, computed from the password age that Windows reports; the same meaning as on Linux |

### 11.5 Software

`CollectSoftwareInventory` is shared and calls the default package manager, which on Windows is the MSI package manager (14.3). `pkg_manager` is `msi`.

### 11.6 Containers and RAUC

The Docker inventories call the docker CLI and work when it is installed. Podman and RAUC inventories find no binary and report nothing, as on a Linux device without them.

## 12. Metrics

| Metric | Source | Mapping |
|---|---|---|
| `cpu` | `GetSystemTimes` **(verified)** | `User` is user time; `System` is kernel time minus idle time, because kernel time includes idle; `Idle` is idle time; the other fields are 0. `Delta` is shared |
| `memory` | `GlobalMemoryStatusEx` **(verified)** | `memfree` is available physical memory in kB; `memutil` uses the existing formula |
| `memory`, swap | `NtQuerySystemInformation(SystemPageFileInformation)` **(verified)** | total and in-use pages summed over all page files; `swaputil` uses the existing formula; 0 without a page file |
| `filesystem` | `GetLogicalDriveStrings`, `GetDriveType`, `GetDiskFreeSpaceEx` **(verified)** | one metric per fixed drive; `id` is the drive, for example `C:`; `avail` in kB; `use` by the existing formula. Drives that are not ready or read-only are skipped |
| `network` | `net.Interfaces()` and `GetIfEntry2Ex` **(verified)** | one metric per interface; `id` is the interface name used in 11.1; `rx_bytes` is `InOctets`, `tx_bytes` is `OutOctets`. The shared code computes deltas |
| `loadavg_weighted` | none | `CollectLoadAverage` returns no metrics and no error |
| `temperature` | none | `CollectTemperature` returns no metrics and no error |

Volumes mounted in a folder without a drive letter are not reported.

## 13. Remote access

### 13.1 Console

`NewConsole` on Windows builds a pseudo-console with `golang.org/x/sys/windows` only. `github.com/creack/pty` compiles on Windows but its start and resize functions return "unsupported", so it is used only in `console_linux.go`.

1. Create two pipes and call `CreatePseudoConsole` with the requested size.
2. Start the process with `CreateProcess`, an attribute list carrying `PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE`, and the flags `EXTENDED_STARTUPINFO_PRESENT` and `CREATE_UNICODE_ENVIRONMENT`.
3. `StartupInfo.Flags` MUST contain `STARTF_USESTDHANDLES` with the three handles left null. Without it the child inherits the agent's own output handle and nothing reaches the pseudo-console **(verified)**.
4. The environment is the agent's plus `TERM=xterm-256color`. The working directory is the root of the system drive. The command line is built with `windows.ComposeCommandLine`.
5. The process SHOULD be created suspended, placed in a job object that has `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, and resumed, so that closing the console, or the end of the agent, ends everything started in it. On Linux the console's shell receives `SIGHUP` in the same situation.

Further requirements:

- `getCurrentUserShell` returns the absolute path of Windows PowerShell (D6). A command sent by the hub replaces it, as on Linux.
- `Resize` calls `ResizePseudoConsole` **(verified)**.
- `Close` ends the process tree, closes the agent's pipe ends and calls `ClosePseudoConsole`. It MUST NOT block when output is unread: the output pipe is closed or drained before or while `ClosePseudoConsole` runs.
- `Console.pty` is an `io.ReadWriteCloser` that reads the output pipe and writes the input pipe; `transport.Pipe` accepts it unchanged. The stream is UTF-8 with VT sequences. Reading returns end-of-file after `ClosePseudoConsole` **(verified)**.

Appendix A.2 gives the verified sequence.

### 13.2 Tunnels and file transfer

TCP and UDP tunnels and file transfer are implemented in `go.qbee.io/transport`, which compiles for Windows and uses only portable packages. No change is specified. Their behaviour is confirmed by the tests of section 16.4. Paths in file transfer are Windows paths.

## 14. Configuration bundles

### 14.1 Overview

| Bundle | Windows |
|---|---|
| `settings`, `parameters`, `metrics_monitor`, `connectivity_watchdog` | shared code |
| `file_distribution` | section 10; after-commands per section 9 |
| `process_watch` | 14.2 |
| `software_management` | 14.3 |
| `package_management` | 14.4 |
| `users`, `sshkeys`, `password` | 14.5 |
| `firewall` | 14.6 |
| `docker_containers`, `docker_compose`, `podman_containers`, `rauc`, `ntp` | 14.7 |

System parameters take these values: `sys.os` is `windows`, `sys.arch` is `x86_64` or `aarch64`, `sys.os_type` is `windows_<arch>`, `sys.flavor` is as in 11.1, `sys.pkg_type` is `msi`, `sys.pkg_arch` is `x64` or `arm64`.

### 14.2 Process watch

The shared logic is unchanged: a process counts as running when the watched name is a substring of some command line. The match is case-sensitive, as on Linux. The start or stop command comes from `shellCommand` and runs through `utils.RunCommand`; an error from `shellCommand` is reported like a failed command. A process that the command starts in the background survives (9.3).

### 14.3 Software management

`app/software/package_manager_msi_windows.go` implements the existing `PackageManager` interface, so `bundle_software_management.go` does not change.

| Method | Behaviour |
|---|---|
| `Type` | `msi` |
| `FileSuffix` | `.msi` |
| `IsSupported` | true |
| `Busy` | true when the Windows Installer mutex `Global\_MSIExecute` exists |
| `ListPackages` | installed products from the registry, cached like the other package managers |
| `ParsePackageFile` | reads the package with `msi.dll` |
| `PackageArchitecture` | `x64` on amd64, `arm64` on arm64 |
| `IsSupportedArchitecture` | amd64 accepts `x64` and `x86`; arm64 accepts `arm64`, `x86` and, from build 22000, `x64` |
| `InstallLocal` | runs Windows Installer |
| `Install`, `UpgradeAll` | "not supported" (D5) |

**Listing.** `ListPackages` reads `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall` in the 64-bit and the 32-bit registry view **(verified)**. It keeps entries that have a `DisplayName`, are not marked `SystemComponent` and have no `ParentKeyName`. `Name` is `DisplayName` and `Version` is `DisplayVersion`. `Architecture` is `x86` for the 32-bit view and the host architecture otherwise. On arm64, for a product installed by Windows Installer, it is read from the cached package, because the 64-bit view holds both arm64 and x64 products.

**Parsing.** `ParsePackageFile` opens the file read-only with `MsiOpenDatabaseW`. It reads `ProductName` and `ProductVersion` from the `Property` table and the platform from summary property 7, the template **(verified)**. `x64` stays `x64`, `Intel` becomes `x86`, `Arm64` becomes `arm64`.

**Consistency.** The shared `isPackageInstalled` compares name, version and architecture. For a product installed from an `.msi`, `ListPackages` MUST report the three values that `ParsePackageFile` returns for that file.

**Installing.** `InstallLocal` runs `msiexec.exe /i <file> /qn /norestart /l*v <log>`.

| Exit code | Meaning |
|---|---|
| 0 | success |
| 3010 | success; the output notes that a restart is required |
| 1618 | another installation is running; an error, retried on the next run |
| other | failure |

The returned output is the end of the log, converted from UTF-16 to UTF-8.

**Service restart.** The shared `restart` uses `GenerateServiceCommand` (7.4). On Windows the service name usually differs from the product name, so configurations set `service_name`. If no such service exists, nothing is restarted.

### 14.4 Package management

`partialUpgrade` and `fullUpgrade` call `Install` and `UpgradeAll`, which report "not supported" (D5). The pre-condition, the busy check and the reboot mode are shared code and work.

### 14.5 Users, SSH keys and passwords

**Users.** `AddUser` creates a local account with `NetUserAdd`.

- The comment is "User added by qbee".
- The password is random, 32 characters, never stored or logged, and set never to expire. This is the counterpart of the locked password that `useradd` produces: the account exists but nobody can sign in with a password.
- The account is added to the local Users group, resolved by SID `S-1-5-32-545`.
- The password MUST be passed to the API, never on a command line (W5).
- The profile SHOULD be created with `CreateProfile`, the counterpart of `--create-home`, so that SSH keys can be placed before the first sign-in.

`RemoveUser` deletes the account with `NetUserDel` and SHOULD delete its profile. It refuses built-in accounts (RID below 1000) with the existing "Cannot remove administrative user" warning. Report texts are the same as on Linux.

**SSH keys.** `authorizedKeysPath` returns:

- for an account in the Administrators group: `%ProgramData%\ssh\administrators_authorized_keys` (D7);
- otherwise: `<profile>\.ssh\authorized_keys`, or an error when the account has no profile yet.

The administrators file is shared by all administrator accounts. `Execute` therefore groups keys by target file and writes each file once, with the union of the keys of all users that map to it. On Linux every user maps to a different file, so the behaviour is unchanged. `secureAuthorizedKeysFile` gives the administrators file the DACL `D:P(A;;FA;;;SY)(A;;FA;;;BA)`, which OpenSSH requires. A file in a profile inherits an ACL that OpenSSH accepts. The files are written whether or not OpenSSH Server is installed, as on Linux.

**Passwords.** `PasswordBundle.Execute` reports "Password management is not supported on Windows" and returns the R6 error. The bundle carries crypt(3) hashes, and Windows cannot set an account password from one.

### 14.6 Firewall

Only the `filter` table and its `INPUT` chain are applied. Any other table or chain is reported as not supported.

| Linux | Windows |
|---|---|
| chain policy `ACCEPT` | default inbound action Allow on all profiles |
| chain policy `DROP` or `REJECT` | firewall enabled and default inbound action Block on all profiles |
| rule with target `ACCEPT` | inbound allow rule |
| rule with target `DROP` or `REJECT` | inbound block rule |
| implicit rules for established connections and loopback | none needed: the firewall is stateful and does not filter loopback |

- A rule's protocol, destination port and source address map to the rule's protocol, local port and remote address. A port range `a:b` becomes `a-b`.
- All rules belong to the rule group `qbee-agent`. The agent creates, compares and removes only rules in that group. Unlike `iptables -F`, it does not touch rules it did not create; the effective policy is therefore the union of existing rules and the agent's.
- Under D4 a rule list MUST be all ACCEPT or all DROP/REJECT. A mixed list is reported as an error and nothing is changed, because Windows evaluates block rules before allow rules whatever their order.
- The bundle is idempotent: the agent compares the wanted rules and default action with the current ones and changes something only when they differ. Reports follow the Linux wording.
- The implementation uses the NetSecurity cmdlets. Every value from the configuration is validated first (W5): the source as an address or prefix with `net/netip`, the port as a number or range, the protocol against the three known values.

### 14.7 Containers and other bundles

- **Docker.** `docker_containers` and `docker_compose` call the docker CLI and need no change. Registry credentials go to `<home>\.docker\config.json` of the agent's account, which the existing code already selects when the user ID is not `0`.
- **Podman, RAUC.** The binaries do not exist; the existing "not found" paths report it.
- **NTP.** The bundle is retired on every system and returns its existing error.

### 14.8 Reboot

`RebootCommand` returns `<System32>\shutdown.exe /r /t 60 /c "qbee-agent: scheduled reboot"`: a restart after one minute, like `shutdown -r +1`. The reboot flow in `agent.RebootSystem` is unchanged. After the command is issued the agent stops, and the service reports exit code 0 (7.2), so the recovery actions do not restart it.

## 15. Build, release and self-update

### 15.1 Build

- `.goreleaser.yaml`: add `windows` to `goos`, with `ignore` entries for the other architectures in the list (`arm`, `mips64le`, `riscv64`), so that Windows is built for `amd64` and `arm64` only. Windows archives are `zip` and contain `qbee-agent.exe` and `ca.cert`, which is `package/share/ssl/ca.cert`. The `nfpms` section stays Linux-only.
- `Makefile`: the `build` target appends `.exe` when `GOOS=windows`.
- Release binaries SHOULD be Authenticode-signed. Unsigned Go binaries are often flagged by SmartScreen and antivirus products.
- No resource file (icon, version information, manifest) is added in the first version; producing one needs an external tool.
- `THIRDPARTY-LICENSES.md` does not change, because no module is added.

### 15.2 Installation

The first version is installed from the zip, from an elevated PowerShell:

```powershell
Expand-Archive qbee-agent_<version>_windows_amd64.zip -DestinationPath "$env:ProgramFiles\qbee"
& "$env:ProgramFiles\qbee\qbee-agent.exe" service install
& "$env:ProgramFiles\qbee\qbee-agent.exe" bootstrap -k <bootstrap key>
Start-Service qbee-agent
```

`service install` comes first because it puts the CA certificate in place, which `bootstrap` needs (7.1). This is the order on Linux too: install the package, bootstrap, start the service.

An MSI is optional and later. GoReleaser's MSI support is limited to its Pro edition. The WiX Toolset is preinstalled on GitHub's Windows runners and can build one in the release workflow. An MSI MUST run `qbee-agent service install` and MUST NOT create the directories or the service itself, so that section 6.2 has one implementation.

### 15.3 Self-update

This section states requirements. The mechanism needs a design spike before it is built.

1. Installing the agent's own `.msi` through the software management bundle MUST upgrade the agent without manual steps and without a reboot.
2. The run that performs the upgrade MUST finish and report normally, and the service MUST then run the new version.
3. The agent MUST NOT wait for anything that waits for the agent to stop. On Linux the package's post-install script asks systemd for a non-blocking restart; the Windows mechanism needs the same shape.
4. A failed upgrade MUST leave the old version running.

Building blocks: a running executable can be renamed, and a new file can be written at its old path, but the old file cannot be deleted until the process exits **(verified)**. The service's recovery actions restart the agent when it stops with a non-zero exit code (7.1).

## 16. Testing and CI

### 16.1 Three gates

| Gate | Runs on | What | From phase |
|---|---|---|---|
| 1. Cross-compile | existing Ubuntu job | `GOOS=windows go build ./...` and `GOOS=windows go vet ./...`, for amd64 and arm64 | 0 |
| 2. Native tests | `ubuntu-latest` and `windows-latest` | `go test ./app/...` | 1 |
| 3. End-to-end | `windows-latest` | the agent binary run on the runner itself (16.4) | 2 |

Today the repository has 216 test functions in 64 files. 80 of them are in the 14 files that drive the agent inside the Linux Docker images; the other 136 run natively.

### 16.2 Existing tests

Existing tests are not rewritten.

- The Docker-based tests skip themselves on Windows through the one `t.Skip` in `runner.NewWithImage`. Their files do not change.
- A native test that cannot compile or cannot hold on Windows gets `//go:build linux`. The split tagged the files that do not compile: `app/configuration/file_manager_test.go`, `app/configuration/file_manager_http_test.go` (it uses a helper of the former), `app/utils/files/files_test.go`, `app/inventory/linux/process_stats_test.go` and the four test files in `app/software`.
- In `app/agent/agent_test.go`, the `realExecution` helper, which calls `syscall.Mkfifo` (line 463), and the two tests that use it are moved as they are to `agent_linux_test.go`. `TestAgent_signedURLTTL_ExecutionInProgress`, which uses the same helper, is moved from `crypto_test.go` to `crypto_linux_test.go`. The rest of both files stays shared.
- `app/configuration/command_linux_test.go` keeps its name and build line and keeps testing the Linux behaviour of the now shared `command.go`.
- The remaining native tests are triaged when gate 2 is switched on. A test is either made portable without weakening it or tagged for Linux. Section 5.6 lists the 18 that fail on Windows after the split.

### 16.3 Contract tests

A contract test lives in an untagged `_test.go` file, has one body and runs on both systems. It asserts behaviour, not mechanism.

To run the same command text under sh and PowerShell, the test binary re-executes itself as a helper, the pattern `os/exec` uses for its own tests. The helper offers the actions `exit <code>`, `print <stream> <text>`, `sleep <duration>`, `flood <bytes>`, `touch <file>` and `spawn <action...>`, which starts another helper in the background and exits. Only a small `helperCommand(args...) string` differs per system: it quotes the path of the test binary for sh, or prefixes `&` and appends `; exit $LASTEXITCODE` for PowerShell.

Required contract tests:

| Subject | Cases |
|---|---|
| `RunCommand` | exit code 0 and non-zero; combined output; only the last 1 MiB of a large output is kept; cancel kills child and grandchild; cancel after the shell exited kills a background child; a background child that finishes before the deadline is waited for; a background child that released the output survives a successful command; an already cancelled context starts nothing; no leaked handles or goroutines after many runs |
| `CheckCondition` | empty condition; exit 0 and exit 1; output is not buffered |
| File manager | create; replace; a second run changes nothing; nested directories are created; a relative path is rejected; a linked directory component is rejected; a partial download is resumed; a wrong digest is rejected; stale partial downloads are removed |
| System inventory | class, OS and architecture are set; the host name matches `os.Hostname`; the boot time is in the past; the default interface exists |
| Process inventory | contains the test process with a non-empty command line; values are within range |
| Port inventory | TCP and UDP sockets opened by the test on `127.0.0.1` appear with the test's command line |
| Metrics | CPU delta fields sum to about 100; memory values are within range; the system volume is reported; every network metric names an existing interface |
| Console | a marker written by the shell is read back; resize succeeds; `Close` ends the process; `Close` with unread output returns within five seconds |

The leak check forces a garbage collection before it counts handles, because on Windows a job handle is released by a cleanup (A.1).

Windows-only unit tests (`_windows_test.go`):

- **Directories.** A base directory is created with the protected ACL and Administrators as owner; a pre-existing directory that grants access to another principal, such as Users, is refused; a pre-existing directory of the current account with no other principal is accepted; a file created inside grants nothing to Users.
- **Service handler.** Requests are fed through the handler's channels, with a stand-in for the command, without installing a service. `Stop` arrives on the registered stop channel, and `Stopped` with exit code 0 follows when the command returns. Control code 128 arrives on the update channel. A stop before any channel is registered ends at once. A command that fails with a missing configuration file gives exit code 0; another error gives a non-zero code. After an expired wait the running commands are terminated and `Stopped` is reported.
- **File manager.** A destination held open without delete sharing fails and leaves the partial download; an installed file has the destination directory's ACL.
- **MSI.** `ParsePackageFile` on a fixture returns the expected name, version and architecture.
- **TPM.** `NewWithoutCredentials` refuses a configuration with `tpm_device`; a key file with the sealed header fails to load. Both errors satisfy `errors.Is(err, errors.ErrUnsupported)`. Neither test needs a TPM.

### 16.4 End-to-end tests on the Windows runner

GitHub's Windows runners are disposable virtual machines with an elevated account, so the agent can change them freely. Windows containers are not used: the runner image has Docker but no cached base images, and pulling them costs several gigabytes per job.

`runner.NewHost(t)` returns a `Runner` with the existing methods (`Exec`, `MustExec`, `CreateFile`, `ReadFile`, `CreateJSON`, `GetStateDirectory`) that act on the host.

- It skips the test unless `QBEE_TEST_HOST=1`, so these tests never run on a developer's machine by accident. CI sets the variable only in the Windows job.
- It builds the agent once per test binary, or uses the binary named by `QBEE_AGENT_BIN`.
- It passes configuration and state directories that do not exist yet, below `t.TempDir()`, so the agent creates them itself, protected as section 6.2 requires.
- `ExecuteTestConfigOnHost(r, config)` mirrors `ExecuteTestConfigInDocker`: it writes the configuration, runs `qbee-agent -c <dir> -s <dir> config -r -f <file>` and parses reports and logs with the existing `ParseTestConfigExecuteOutput`.

Every test removes what it created (accounts, firewall rules, services, installed products) in `t.Cleanup`, and names such objects with the prefix `qbee-test-`.

Required end-to-end tests:

- file distribution with a template and an after-command
- process watch, starting and stopping a process
- users: add and remove
- SSH keys for a standard and an administrator account
- firewall: default action and rules; a mixed list is rejected
- software management: install a small test `.msi`, built in the job with the preinstalled WiX Toolset, then verify the software inventory and that a second run changes nothing
- service: install, start, control code 128, stop, uninstall
- service on a device that is not bootstrapped: the start ends with exit code 0 and is not repeated
- service with a bootstrap key that cannot complete: the service stays running past the 30-second start limit and stops on request
- remote console started from the service
- one TCP tunnel and one file transfer round trip
- Docker: one container from a small Windows base image

### 16.5 Workflow changes

`.github/workflows/pr-test.yml` gains two jobs. The existing jobs do not change.

```yaml
  cross-compile-windows:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        goarch: ["amd64", "arm64"]
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0
        with:
          go-version-file: 'go.mod'
      - name: Build and vet for Windows
        env:
          GOOS: windows
          GOARCH: ${{ matrix.goarch }}
        run: go build ./... && go vet ./...

  test-windows:
    runs-on: windows-latest
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0
        with:
          go-version-file: 'go.mod'
      - name: Test
        env:
          QBEE_TEST_HOST: "1"
        run: go test ./app/...
```

- `golangci-lint` is run a second time with `GOOS=windows`.
- `windows-11-arm` MAY be added to `test-windows` as a second runner.
- Runner facts, read from the `actions/runner-images` README on 16 December 2026: `windows-latest` is Windows Server 2025 on x64; `windows-11-arm` exists for arm64; WiX Toolset 3.14 and Docker are preinstalled; Go 1.27 is cached.

## 17. Delivery phases

Phases 2, 3 and 4 depend only on phase 1 and can proceed in parallel. Each phase is complete when its criteria hold in CI. What the split left open in a row of section 5.2 is delivered by the phase that implements the row's section.

| Phase | Delivers | Complete when |
|---|---|---|
| 0. Split | the part of section 5.2 that the build needs, as section 5.6 lists it: verbatim moves, build lines and Windows files returning the R6 error; gate 1 | the Linux jobs pass with no test edits beyond 16.2; `GOOS=windows go build ./...` and `go vet ./...` pass for both architectures |
| 1. Agent lifecycle | sections 6 and 7; the `checkTPMSupport` guard of section 8; system inventory; CPU, memory, disk and network metrics; `.gitattributes`; gate 2 | a device bootstraps, appears online with inventory and metrics, and stays online across a service restart and a reboot; the directory, service handler and TPM tests pass |
| 2. Configuration engine | sections 9 and 10; process watch; reboot; process and port inventory; gate 3 with its first tests | the `RunCommand`, `CheckCondition`, file manager and inventory contract tests pass on both systems |
| 3. Remote access | section 13 | the console contract tests pass; console from the service, tunnel and file transfer pass end to end |
| 4. System management | sections 14.3 to 14.7; user and software inventory | the end-to-end tests of 16.4 for users, SSH keys, firewall, software and Docker pass |
| 5. Distribution | section 15; README instructions for Windows | a released build installs from the zip and upgrades itself on a test device |

## 18. Known limitations

On the device:

- The device key cannot be sealed to a TPM (8).
- Scripts are PowerShell. Their exit-code rules differ from sh (9.2).
- Unix owner and mode in a file distribution are ignored.
- Paths through junctions, symbolic links and volume mount points, and UNC paths, are rejected (10.1).
- A cancelled command takes every process it started with it; there is no `setsid` escape. A command that is running when the agent crashes is not stopped (9.3).
- Load average and temperature are not reported. Volumes without a drive letter are not measured.
- Only local accounts are listed and managed.
- The password bundle, Podman, RAUC, installs by package name, "upgrade all" and the elevation command are not supported.
- The firewall bundle manages only its own rule group and accepts only uniform rule lists (14.6).
- Administrator accounts share one SSH key file (14.5).
- `boot_time` follows the system uptime counter. With Fast Startup enabled, a shutdown followed by a power-on does not reset it.

Outside this repository, the device hub and its user interface should be checked for:

- validation that requires a leading `/` in destination paths
- package file suffixes limited to `.deb` and `.rpm`
- a remote console request that names a Unix shell explicitly
- a file browser that assumes a single root
- bootstrap instructions and agent downloads per operating system
- configuration forms for bundles that Windows does not support

## Appendix A. Reference sequences

These are condensed from the prototypes. They show the calls and their order; error handling is shortened.

### A.1 Starting a command inside a job object

```go
var procNtResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

func ExecuteCommand(cmd *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil) // no limits: closing the handle kills nothing
	if err != nil {
		return err
	}
	cmd.Cancel = func() error { return windows.TerminateJobObject(job, 1) }
	runtime.AddCleanup(cmd, func(h windows.Handle) { _ = windows.CloseHandle(h) }, job)

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP

	if err = cmd.Start(); err != nil {
		return err
	}

	const access = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE | windows.PROCESS_SUSPEND_RESUME
	process, err := windows.OpenProcess(access, false, uint32(cmd.Process.Pid))
	if err == nil {
		defer windows.CloseHandle(process)
		if err = windows.AssignProcessToJobObject(job, process); err == nil {
			if status, _, _ := procNtResumeProcess.Call(uintptr(process)); status != 0 {
				err = windows.NTStatus(status)
			}
		}
	}
	if err != nil {
		_ = cmd.Process.Kill() // never leave a suspended process behind
		_ = cmd.Wait()
		return err
	}

	return cmd.Wait()
}
```

The prototype verified the suspended start, the assignment, `NtResumeProcess`, `TerminateJobObject` and the survival of background processes. Not part of the prototype, and left out above:

- `runtime.AddCleanup` is the suggested way to tie the handle to the command. The cleanup and the `Cancel` closure capture the handle, not `cmd`.
- The job is added to the list of `TerminateRunningCommands` before the start and removed after the wait.
- If the context ends between `Start` and the assignment, `Cancel` runs on a still empty job. The function SHOULD notice that `Cancel` has run and terminate the job again after the assignment.
- `NtResumeProcess` is undocumented but stable. The documented alternative is to enumerate the threads of the new process (`Thread32First`, `Thread32Next`) and call `ResumeThread`.

### A.2 Pseudo-console

```go
var inRead, inWrite, outRead, outWrite windows.Handle
_ = windows.CreatePipe(&inRead, &inWrite, nil, 0)
_ = windows.CreatePipe(&outRead, &outWrite, nil, 0)

var console windows.Handle
_ = windows.CreatePseudoConsole(windows.Coord{X: int16(cols), Y: int16(rows)}, inRead, outWrite, 0, &console)
_ = windows.CloseHandle(inRead) // the pseudo-console holds its own duplicates
_ = windows.CloseHandle(outWrite)

attrs, _ := windows.NewProcThreadAttributeList(1)
defer attrs.Delete()
_ = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, unsafe.Pointer(console), unsafe.Sizeof(console))

si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
si.Cb = uint32(unsafe.Sizeof(*si))
si.Flags = windows.STARTF_USESTDHANDLES // null handles: do not inherit the agent's own

pi := new(windows.ProcessInformation)
_ = windows.CreateProcess(nil, commandLine, nil, nil, false,
	windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT,
	environment, workingDirectory, &si.StartupInfo, pi)

input := os.NewFile(uintptr(inWrite), "conin")   // write keystrokes here
output := os.NewFile(uintptr(outRead), "conout") // read the VT stream here

_ = windows.ResizePseudoConsole(console, windows.Coord{X: 120, Y: 40})
windows.ClosePseudoConsole(console) // output then returns end-of-file
```

### A.3 Protected directory and ACL reset

```go
// create: the directory never exists without this descriptor
sd, _ := windows.SecurityDescriptorFromString("O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
sa := &windows.SecurityAttributes{
	Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
	SecurityDescriptor: sd,
}
_ = windows.CreateDirectory(path16, sa)

// reset: an empty, unprotected DACL makes a moved file inherit from its new directory
emptySD, _ := windows.SecurityDescriptorFromString("D:")
emptyACL, _, _ := emptySD.DACL()
_ = windows.SetNamedSecurityInfo(file, windows.SE_FILE_OBJECT,
	windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION,
	nil, nil, emptyACL, nil)
```

`windows.ACLFromEntries(nil, nil)` panics in `x/sys` v0.49.0; build the empty ACL from the SDDL string `D:` as shown.

The owner of an open directory is read with `windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)`. The default owner of the process comes from `windows.GetTokenInformation` with the class `windows.TokenOwner`; `x/sys` has no struct for the result, which is a single `*windows.SID`.

### A.4 Package metadata from `msi.dll`

| Step | Call |
|---|---|
| open read-only | `MsiOpenDatabaseW(path, 0, &db)` |
| query a property | `MsiDatabaseOpenViewW(db, query, &view)`, `MsiViewExecute(view, 0)`, `MsiViewFetch(view, &record)`, `MsiRecordGetStringW(record, 1, buffer, &size)` |
| platform | `MsiGetSummaryInformationW(db, nil, 0, &summary)`, `MsiSummaryInfoGetPropertyW(summary, 7, ...)`, which returns for example `x64;1033` |
| close | `MsiCloseHandle` on every handle |

The query is ``SELECT `Value` FROM `Property` WHERE `Property`='ProductName'``. Handles are 32-bit.

### A.5 Socket tables

`GetExtendedTcpTable` and `GetExtendedUdpTable` return a 4-byte row count followed by fixed-size rows. Ports are in network byte order in the low two bytes of their 4-byte field; process IDs are little-endian.

| Table | Class | Row size | Layout (bytes) |
|---|---|---|---|
| TCP, IPv4 | `TCP_TABLE_OWNER_PID_LISTENER` (3) | 24 | state 4, local address 4, local port 4, remote address 4, remote port 4, PID 4 |
| TCP, IPv6 | `TCP_TABLE_OWNER_PID_LISTENER` (3) | 56 | local address 16, scope 4, local port 4, remote address 16, scope 4, remote port 4, state 4, PID 4 |
| UDP, IPv4 | `UDP_TABLE_OWNER_PID` (1) | 12 | local address 4, local port 4, PID 4 |
| UDP, IPv6 | `UDP_TABLE_OWNER_PID` (1) | 28 | local address 16, scope 4, local port 4, PID 4 |

### A.6 Other system queries

| Need | Call | Notes |
|---|---|---|
| process list with CPU time and memory | `windows.NtQuerySystemInformation(windows.SystemProcessInformation, ...)` | grow the buffer on `STATUS_INFO_LENGTH_MISMATCH`; follow `NextEntryOffset` |
| command line of a process | `windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, ...)` | the handle needs `PROCESS_QUERY_LIMITED_INFORMATION`; the buffer starts with an `NTUnicodeString` |
| owner of a process | `OpenProcessToken`, `GetTokenUser`, `LookupAccount` | |
| page files | `windows.NtQuerySystemInformation(18, ...)` | entries hold `NextEntryOffset`, `TotalSize`, `TotalInUse`, `PeakUsage` (32-bit, in pages) and the file name; mind W4 |
| CPU times | `kernel32!GetSystemTimes` | not wrapped by `x/sys` |
| memory | `kernel32!GlobalMemoryStatusEx` | not wrapped by `x/sys` |
| local accounts | `windows.NetUserEnum(nil, 3, 2, ...)` | `x/sys` defines no `USER_INFO_3`; declare it locally; free with `NetApiBufferFree` |

## Appendix B. Verification record

Prototypes were run on a Windows 11 Pro virtual machine (build 26200, x64) with a virtual TPM 2.0, in an elevated administrator session, with Go 1.27.5 and the module versions of the baseline. They used test programs outside this repository. Nothing persistent was changed on the machine: no service, account or firewall rule was created, and no TPM object was persisted or evicted.

Verified:

| Topic | Result |
|---|---|
| Build | all current dependencies compile for windows/amd64 and windows/arm64; type-checking the tree for Windows reports 78 errors, all with the causes addressed in sections 5.2 and 16.2 |
| `os.Root` | behaviour stated in sections 10.1 to 10.3: volume root, `Chown`, directory sync, `Rename`, junctions |
| Job objects | tree termination, pipe closure, survival without kill-on-close (9.3) |
| Pseudo-console | creation, I/O, resize, close, and the `STARTF_USESTDHANDLES` requirement (13.1) |
| PowerShell | quoting, exit codes, `-EncodedCommand` and `cmd.exe` failures, length limit, start-up time (9.1, 9.2) |
| System data | version, registry values, host names, uptime, CPU times, memory, page files, drives, interface counters, default interface (11.1, 12) |
| Inventory sources | processes with owner and command line, local accounts, the four socket tables, registry software list (11.2 to 11.5) |
| TPM exclusion | on a copy of the baseline with `tpm.go` renamed, the Windows stubs and the `checkTPMSupport` call: the Windows build imports no go-tpm package (nine before), the two compile errors in `tpm.go` are gone and no new one appears; the Linux build and type-check pass (8) |
| TPM, for the record only | open through TPM Base Services; persistent handles `0x81000001` (matches the standard RSA storage key template), `0x81000003` and `0x81010001`; none at `0x81000002`; seal and unseal with and without PCR 7 using the provisioned key (8) |
| ACLs | default ACL of `%ProgramData%` and of `C:\`; atomic protected creation with Administrators as owner; inheritance; a moved file keeps its ACL; reset by path; owner read by handle; `SetSecurityInfo` denied on a handle from `os.OpenFile` (6.1, 6.2, 10.3) |
| MSI | metadata read with `msi.dll` from installer packages cached on the machine (14.3) |
| Executable replacement | rename aside and write new: allowed; delete while running: denied (15.3) |
| Split | in this repository, with the changes of section 5.6: `go build ./...` passes for windows/amd64, windows/arm64 and six Linux architectures (amd64, arm64, arm, 386, mips64le, riscv64); `go vet ./...` passes for both systems on amd64 and arm64; every test binary links for windows/amd64 and linux/amd64. The compiled code for linux/amd64 was compared with the baseline symbol by symbol: 9,216 of 9,222 are identical. The six that differ are the two functions with a substituted call, where the compiler inlines the new wrapper so the same call is made; `software.init`, which makes the same calls but now builds `PackageManagers` after the package's regular expressions instead of before; and three package initialisation records with the same entries in another order. The same 216 test functions compile for Linux before and after |
| Service output | with `log.SetOutput`, `os.Stdout`, `os.Stderr` and the two standard handles pointed at a file, the file received `fmt`, `log` and `println` output and the trace of a panic in a goroutine; a file open through `os.OpenFile` cannot be renamed, one opened with delete sharing can (7.3) |

Not verified, and therefore to be confirmed by the tests of section 16:

- the Linux test suite on the split: it was not run, because the machine has no Docker; the comparison in the row "Split" stands in for it until the Linux jobs run
- anything in the service context (session 0, LocalSystem): the service handler under the real service control manager, a pseudo-console started from a service, PowerShell start-up time
- the service control manager's reaction to the exit codes of section 7.2: a restart after a non-zero code, none after 0
- output redirection in a process that starts with no standard handles at all, as a service does; the prototype started with handles to the null device
- `NetUserAdd`, `NetUserDel`, `CreateProfile`, group membership
- the NetSecurity cmdlets and the firewall mapping
- OpenSSH Server accepting the key files
- `msiexec` runs, exit codes and log format
- tunnels and file transfer at run time
- Docker on Windows
- Windows 10, Windows Server and arm64
- a handle-relative open with `WRITE_DAC` for the ACL reset
