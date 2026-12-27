import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import type { AgentTask } from "@multica/core/types/agent";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { TaskTerminalButton } from "./task-terminal";

vi.mock("@multica/core/api", () => ({ api: { createTaskTerminalTicket: vi.fn().mockRejectedValue(new Error("This run has no interactive terminal.")) } }));
vi.mock("@xterm/xterm", () => ({ Terminal: vi.fn() }));
vi.mock("@xterm/addon-fit", () => ({ FitAddon: vi.fn() }));

describe("TaskTerminalButton", () => {
 it("opens the terminal for its task and explains an unavailable headless run", async () => {
   render(<QueryClientProvider client={new QueryClient()}><TaskTerminalButton task={{ id: "task-123", status: "running" } as AgentTask} agentName="Claude" /></QueryClientProvider>);
   fireEvent.click(screen.getByRole("button", { name: "Open terminal" }));
   expect(await screen.findByRole("dialog")).toBeTruthy();
   expect(screen.getByText("Claude · Terminal")).toBeTruthy();
   await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("no interactive terminal"));
   expect(api.createTaskTerminalTicket).toHaveBeenCalledWith("task-123", false);
   expect(screen.getByRole("button", { name: "Reconnect terminal" })).toBeTruthy();
   expect(screen.queryByRole("button", { name: "Reconnect" })).toBeNull();
   expect(screen.queryByRole("button", { name: "Take control" })).toBeNull();
   expect(screen.queryByRole("button", { name: "Switch to read-only" })).toBeNull();
 });
 it("stops automatic retries when the task is no longer available", async () => {
   vi.useFakeTimers();
   vi.mocked(api.createTaskTerminalTicket).mockClear();
   vi.mocked(api.createTaskTerminalTicket).mockRejectedValueOnce(Object.assign(new Error("This run ended."), { status: 409 }));
   const view = render(<QueryClientProvider client={new QueryClient()}><TaskTerminalButton task={{ id: "ended-task", status: "running" } as AgentTask} agentName="Claude" /></QueryClientProvider>);
   try {
     await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Open terminal" })); });
     expect(screen.getByRole("status").textContent).toBe("Unavailable");
     await act(async () => { await vi.advanceTimersByTimeAsync(60000); });
     expect(api.createTaskTerminalTicket).toHaveBeenCalledTimes(1);
     expect(screen.getByRole("button", { name: "Reconnect terminal" })).toBeTruthy();
   } finally { view.unmount(); vi.useRealTimers(); }
 });
 // Real selection and clipboard behaviour needs a browser: scripts/terminal-browser-smoke.mjs.
 it("copies a selection on Ctrl+C and otherwise leaves the key to the CLI", async () => {
   let onKey: (event: KeyboardEvent) => boolean = () => true;
   let selected = "picked text";
   const on = () => ({ dispose: vi.fn() });
   const terminal = {
     cols: 80, rows: 24, options: {}, modes: { mouseTrackingMode: "none" },
     loadAddon: vi.fn(), open: vi.fn(), dispose: vi.fn(), focus: vi.fn(), write: vi.fn(),
     onData: on, onSelectionChange: on, onWriteParsed: on,
     attachCustomKeyEventHandler: (handler: typeof onKey) => { onKey = handler; },
     getSelection: () => selected, hasSelection: () => selected !== "", clearSelection: () => { selected = ""; },
   };
   vi.mocked(Terminal).mockImplementation(function () { return terminal as unknown as Terminal; });
   vi.mocked(FitAddon).mockImplementation(function () { return { fit: vi.fn() } as unknown as FitAddon; });
   vi.stubGlobal("WebSocket", class { static OPEN = 1; close() {} send() {} });
   const writeText = vi.fn().mockResolvedValue(undefined);
   vi.stubGlobal("navigator", Object.assign(Object.create(navigator), { clipboard: { writeText } }));
   vi.mocked(api.createTaskTerminalTicket).mockResolvedValueOnce({ ticket: "t" });
   const view = render(<QueryClientProvider client={new QueryClient()}><TaskTerminalButton task={{ id: "copy-task", status: "running" } as AgentTask} agentName="Claude" /></QueryClientProvider>);
   const press = (init: KeyboardEventInit = {}, type = "keydown") => onKey(new KeyboardEvent(type, { key: "c", keyCode: 67, ctrlKey: true, ...init } as KeyboardEventInit));
   try {
     fireEvent.click(screen.getByRole("button", { name: "Open terminal" }));
     await waitFor(() => expect(terminal.open).toHaveBeenCalled());
     expect(press()).toBe(false);
     await waitFor(() => expect(selected).toBe(""));
     expect(writeText).toHaveBeenCalledWith("picked text");
     expect(press({ repeat: true })).toBe(false); // still held: not an interrupt
     press({}, "keyup");
     expect(press()).toBe(true); // released and pressed again: interrupt
     expect(writeText).toHaveBeenCalledTimes(1);
   } finally { view.unmount(); vi.unstubAllGlobals(); }
 });
});
