# Module: .

> **Module:** `.` | **Source Files:** `main.go`
> **Depends On:** [`cmd`](cmd.md) | **Used By:** none

## Purpose & Responsibilities

The root module is the process bootstrap for `code-reducer`: its single responsibility is to translate a Go program lifecycle into an OS process lifecycle. It hands control to the Cobra root command exported by `cmd.RootCmd`, observes the returned error, and converts a non-nil error into a diagnostic on standard error plus a non-zero exit status. Everything that gives `code-reducer` meaning — flag definitions, configuration resolution, repository analysis, model invocation, wiki output — lives behind the `cmd` boundary; `main` exists only so that the binary is a thin, dependency-free shim over an otherwise importable command tree.

This split is what makes `cmd` reusable: because the root package contains no domain types and no command logic, `cmd.RootCmd` can be mounted into another `main`, embedded in tests, or wrapped without dragging a binary entry point along.

## Key Flows & Interactions

The module contributes exactly one flow, and its whole logic is the error contract around the command tree.

```mermaid
flowchart TD
    M["main()"] --> E["cmd.RootCmd.Execute()"]
    E -->|"err == nil"| OK["normal process exit"]
    E -->|"err != nil"| F["fmt.Fprintf(os.Stderr, ...)"]
    F --> X["os.Exit(1)"]
```

The interaction is deliberately one-directional: `main` cannot influence how a command behaves, only how failure is reported. The exit code is therefore the sole machine-readable signal available to shell scripts, CI jobs, or wrappers around `generate`, `search`, and `read`; any richer success/failure modelling must be expressed by making `cmd.RootCmd.Execute()` return an error rather than by inspecting state here.

## Design Decisions, Invariants & Gotchas

- **Error channel is stderr, result channel is stdout.** Routing `Execution failed: %v` to `os.Stderr` keeps standard output reserved for whatever a subcommand prints, which is what allows `search` and `read` output to be piped into other tools without status noise contaminating it.
- **Exit code 1 is unconditional.** Any error returned from `cmd.RootCmd.Execute()` collapses to the same status. Callers cannot distinguish a flag-usage problem from a pipeline failure by exit code alone, so diagnostics text — not the status — is the discriminating signal.
- **`os.Exit` bypasses deferred work.** Because `main` terminates the process directly, resource release, cache flushing, and context cancellation must all be completed inside the command execution path (which runs under a signal-derived context) rather than relying on `main`-scope defers.
- **Invariant:** the root module imports `cmd` and the standard library only. Any need for a domain type in `main` is a signal that the type belongs behind a `cmd` entry point instead.
- **Gotcha for contributors:** adding behaviour to `main` (signal handling, logging setup, environment normalisation) would duplicate what the `cmd` layer already owns; such behaviour belongs in the command tree, keeping this file at its current 15 lines.

## Component Roles

- `main.go`: declares `package main` and the sole function `main`, which invokes `cmd.RootCmd.Execute()`, prints `Execution failed: %v` to `os.Stderr` on failure, and terminates with `os.Exit(1)`.
