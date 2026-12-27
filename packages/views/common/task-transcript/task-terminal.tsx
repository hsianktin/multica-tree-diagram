"use client";

import { useEffect, useRef, useState } from "react";
import type { ITheme, Terminal } from "@xterm/xterm";
import type { FitAddon } from "@xterm/addon-fit";
import { Copy, RotateCw, TerminalSquare } from "lucide-react";
import { api } from "@multica/core/api";
import { useTaskTerminalTicket } from "@multica/core/agents";
import type { AgentTask } from "@multica/core/types/agent";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@multica/ui/components/ui/dialog";
import { copyText } from "@multica/ui/lib/clipboard";
import "@xterm/xterm/css/xterm.css";

export function TaskTerminalButton({ task, agentName }: { task: AgentTask; agentName: string }) {
  const [open, setOpen] = useState(false);
  return <>
    <button type="button" aria-label="Open terminal" title="Open terminal"
      className="flex items-center justify-center rounded p-1 text-muted-foreground hover:bg-accent/50 hover:text-foreground"
      onClick={(event) => { event.preventDefault(); event.stopPropagation(); setOpen(true); }}>
      <TerminalSquare className="h-3.5 w-3.5" />
    </button>
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent className="flex h-[85vh] w-[94vw] max-w-none! flex-col gap-3 p-4" aria-describedby="terminal-description">
        <DialogTitle>{agentName} · Terminal</DialogTitle>
        <p id="terminal-description" className="text-caption text-muted-foreground">
          Task {task.id.slice(0, 8)} · Closing detaches and keeps the agent running.
        </p>
        {open && <TerminalSession taskId={task.id} />}
      </DialogContent>
    </Dialog>
  </>;
}

function TerminalSession({ taskId }: { taskId: string }) {
  const { mutateAsync: createTicket } = useTaskTerminalTicket(taskId);
  const container = useRef<HTMLDivElement>(null);
  const reconnect = useRef(() => {});
  const [status, setStatus] = useState("Connecting…");
  const [error, setError] = useState("");
  const [interrupted, setInterrupted] = useState(false);
  const copySelection = useRef(() => {});
  const [hasSelection, setHasSelection] = useState(false);
  const [mouseTracking, setMouseTracking] = useState(false);
  const [copyResult, setCopyResult] = useState("");

  useEffect(() => {
    let disposed = false;
    let socket: WebSocket | undefined;
    let terminal: Terminal | undefined;
    let fit: FitAddon | undefined;
    let ready = false;
    let generation = 0;
    let failures = 0;
    let retryTimer: number | undefined;
    let handshakeTimer: number | undefined;
    let scrollFrame = 0;
    let pendingScroll = 0;
    let cleanupTerminal = () => {};

    const resize = () => {
      if (disposed || !terminal || !fit) return;
      fit.fit();
      if (ready && socket?.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: "resize", cols: terminal.cols, rows: terminal.rows }));
      }
    };
    const scheduleRetry = () => {
      if (disposed || retryTimer !== undefined) return;
      const delay = Math.min(1000 * 2 ** Math.min(failures++, 4), 10000);
      setInterrupted(true);
      setStatus("Connection interrupted · Reconnecting…");
      retryTimer = window.setTimeout(() => {
        retryTimer = undefined;
        void connect();
      }, delay);
    };

    async function initializeTerminal() {
      const [{ Terminal }, { FitAddon }] = await Promise.all([import("@xterm/xterm"), import("@xterm/addon-fit")]);
      if (disposed || !container.current || terminal) return;
      const styles = getComputedStyle(container.current);
      terminal = new Terminal({
        cursorBlink: true,
        fontSize: Number.parseFloat(styles.getPropertyValue("--text-body")) || 14,
        fontFamily: styles.getPropertyValue("--font-mono").trim() || "monospace",
        // History lives in tmux and is reached through the bridge; a local
        // buffer would only add a scrollbar that cannot reach it.
        scrollback: 0,
        screenReaderMode: true,
        // Shift+drag selects under mouse tracking elsewhere; macOS needs this.
        macOptionClickForcesSelection: true,
        theme: terminalTheme(container.current),
      });
      fit = new FitAddon();
      terminal.loadAddon(fit);
      terminal.open(container.current);
      fit.fit();
      const themeObserver = new MutationObserver(() => {
        if (container.current && terminal) terminal.options.theme = terminalTheme(container.current);
      });
      themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "style", "data-theme"] });
      const wheelContainer = container.current;
      const queueScroll = (lines: number) => {
        pendingScroll += lines;
        if (!scrollFrame) scrollFrame = window.requestAnimationFrame(() => {
          if (ready && socket?.readyState === WebSocket.OPEN) {
            socket.send(JSON.stringify({ type: "scroll", lines: Math.max(-100, Math.min(100, pendingScroll)) }));
          }
          pendingScroll = 0;
          scrollFrame = 0;
        });
      };
      const wheel = (event: WheelEvent) => {
        // Preserve native mouse protocols when requested by the agent.
        if (!terminal || terminal.modes.mouseTrackingMode !== "none" || event.ctrlKey) return;
        event.preventDefault();
        event.stopPropagation();
        if (!ready || socket?.readyState !== WebSocket.OPEN || event.deltaY === 0) return;
        const pixels = event.deltaY * (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? terminal.rows * 16 : 1);
        queueScroll(-Math.sign(pixels) * Math.max(1, Math.round(Math.abs(pixels) / 16)));
      };
      let touch: { id: number; x: number; y: number; lastY: number; remainder: number; scrolling: boolean } | undefined;
      const touchStart = (event: TouchEvent) => {
        // xterm's document-level touch handler only scrolls its local buffer.
        // Keep native tap/pinch defaults, but own history gestures in this surface.
        event.stopPropagation();
        const point = event.touches.length === 1 ? event.touches[0] : undefined;
        touch = point ? { id: point.identifier, x: point.clientX, y: point.clientY, lastY: point.clientY, remainder: 0, scrolling: false } : undefined;
      };
      const touchMove = (event: TouchEvent) => {
        event.stopPropagation();
        if (!touch || event.touches.length !== 1) { touch = undefined; return; }
        const point = event.touches[0];
        if (!point || point.identifier !== touch.id) return;
        if (!touch.scrolling) {
          const dy = point.clientY - touch.y;
          if (Math.abs(dy) < 6 || Math.abs(dy) <= Math.abs(point.clientX - touch.x)) return;
          touch.scrolling = true;
        }
        event.preventDefault();
        if (!ready || socket?.readyState !== WebSocket.OPEN || !terminal) return;
        const lineHeight = wheelContainer.querySelector(".xterm-screen")?.getBoundingClientRect().height;
        const cellHeight = lineHeight ? lineHeight / terminal.rows : terminal.options.fontSize || 14;
        touch.remainder += (point.clientY - touch.lastY) / cellHeight;
        touch.lastY = point.clientY;
        const lines = Math.trunc(touch.remainder);
        if (lines) { touch.remainder -= lines; queueScroll(lines); }
      };
      const touchEnd = (event: TouchEvent) => {
        event.stopPropagation();
        // A swipe must not synthesize a tap that opens the phone keyboard.
        if (touch?.scrolling) event.preventDefault();
        touch = undefined;
      };
      wheelContainer.addEventListener("wheel", wheel, { capture: true, passive: false });
      wheelContainer.addEventListener("touchstart", touchStart, { capture: true, passive: true });
      wheelContainer.addEventListener("touchmove", touchMove, { capture: true, passive: false });
      wheelContainer.addEventListener("touchend", touchEnd, { capture: true, passive: false });
      wheelContainer.addEventListener("touchcancel", touchEnd, { capture: true, passive: false });
      let copyKeyHeld = false;
      let copyResultTimer: number | undefined;
      const copy = async () => {
        const text = terminal?.getSelection();
        if (!text) return;
        const ok = await copyText(text);
        if (disposed) return;
        // Dropping the selection hands the next Ctrl+C back to the CLI.
        if (ok && terminal?.getSelection() === text) terminal.clearSelection();
        setCopyResult(ok ? "Copied" : "Copy failed");
        window.clearTimeout(copyResultTimer);
        copyResultTimer = window.setTimeout(() => setCopyResult(""), 2000);
      };
      copySelection.current = () => { void copy(); };
      // xterm turns Ctrl+C into an interrupt even over a selection, so the
      // browser never copies. Without a selection the key is left to xterm.
      terminal.attachCustomKeyEventHandler((event) => {
        // keyCode is what xterm maps to ^C, on any keyboard layout.
        if (event.keyCode !== 67) return true;
        if (event.type === "keyup") { copyKeyHeld = false; return true; }
        if (event.type !== "keydown" || event.altKey || !(event.ctrlKey || event.metaKey)) return true;
        // Holding the key must not turn a copy into an interrupt.
        if (!terminal?.hasSelection() && !(event.repeat && copyKeyHeld)) { copyKeyHeld = false; return true; }
        event.preventDefault();
        if (!event.repeat) { copyKeyHeld = true; void copy(); }
        return false;
      });
      const syncSelection = () => { if (!disposed) setHasSelection(terminal?.hasSelection() === true); };
      const selection = terminal.onSelectionChange(syncSelection);
      // xterm stays silent when the range it cleared is selected again, so look
      // once its own mouseup handler has run.
      const mouseUp = () => { window.setTimeout(syncSelection); };
      window.addEventListener("mouseup", mouseUp, true);
      const parsed = terminal.onWriteParsed(() => setMouseTracking(terminal?.modes.mouseTrackingMode !== "none"));
      // Any-motion tracking reports every move as user input, and xterm drops
      // the selection on user input. Hold those reports while text is selected.
      const mouseMove = (event: MouseEvent) => {
        if (event.buttons === 0 && terminal?.hasSelection() && terminal.modes.mouseTrackingMode === "any") event.stopPropagation();
      };
      wheelContainer.addEventListener("mousemove", mouseMove, true);
      const observer = new ResizeObserver(resize);
      observer.observe(wheelContainer);
      const input = terminal.onData((data) => {
        if (ready && socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ type: "input", data }));
      });
      cleanupTerminal = () => {
        window.cancelAnimationFrame(scrollFrame);
        wheelContainer.removeEventListener("wheel", wheel, true);
        wheelContainer.removeEventListener("touchstart", touchStart, true);
        wheelContainer.removeEventListener("touchmove", touchMove, true);
        wheelContainer.removeEventListener("touchend", touchEnd, true);
        wheelContainer.removeEventListener("touchcancel", touchEnd, true);
        wheelContainer.removeEventListener("mousemove", mouseMove, true);
        window.removeEventListener("mouseup", mouseUp, true);
        window.clearTimeout(copyResultTimer);
        copySelection.current = () => {};
        selection.dispose();
        parsed.dispose();
        observer.disconnect();
        themeObserver.disconnect();
        input.dispose();
        terminal?.dispose();
      };
    }

    async function connect() {
      const current = ++generation;
      ready = false;
      window.clearTimeout(handshakeTimer);
      // Every attempt authenticates again: terminal tickets are single-use.
      const previous = socket;
      socket = undefined;
      previous?.close();
      try {
        const auth = await createTicket(false);
        if (disposed || current !== generation) return;
        if (!auth.ticket) throw new Error("The server did not authorize a terminal connection.");
        await initializeTerminal();
        if (disposed || current !== generation) return;
        const url = new URL(api.getBaseUrl() || "/", window.location.origin);
        url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
        url.pathname = "/api/terminal/ws";
        url.search = "";
        url.hash = "";
        const ws = new WebSocket(url);
        socket = ws;
        ws.binaryType = "arraybuffer";
        const active = () => !disposed && socket === ws;
        handshakeTimer = window.setTimeout(() => { if (active() && !ready) ws.close(); }, 10000);
        ws.onopen = () => { if (active()) ws.send(JSON.stringify({ ticket: auth.ticket })); };
        ws.onmessage = (event) => {
          if (!active()) return;
          if (event.data instanceof ArrayBuffer) { terminal?.write(new Uint8Array(event.data)); return; }
          try {
            const message = JSON.parse(String(event.data));
            if (message.type === "ready") {
              window.clearTimeout(handshakeTimer);
              ready = true;
              failures = 0;
              setInterrupted(false);
              setError("");
              setStatus("Connected");
              resize();
              // Reconnection must not steal focus from another control.
              if (current === 1 && !window.matchMedia("(pointer: coarse)").matches) terminal?.focus();
            }
            if (message.type === "error") {
              setError(String(message.message || "Terminal connection failed."));
              ws.close();
            }
          } catch {
            setError("The terminal sent an invalid response.");
            ws.close();
          }
        };
        ws.onerror = () => { if (active()) ws.close(); };
        ws.onclose = () => { if (active()) { window.clearTimeout(handshakeTimer); ready = false; scheduleRetry(); } };
      } catch (cause) {
        if (disposed || current !== generation) return;
        setError(cause instanceof Error ? cause.message : "Terminal connection failed.");
        // Permission failures and ended/headless tasks need user action;
        // network and server failures retry automatically.
        const code = cause && typeof cause === "object" && "status" in cause ? cause.status : undefined;
        if (typeof code === "number" && code >= 400 && code < 500 && code !== 429) {
          setInterrupted(true);
          setStatus("Unavailable");
        } else scheduleRetry();
      }
    }

    const retryNow = () => {
      window.clearTimeout(retryTimer);
      retryTimer = undefined;
      void connect();
    };
    reconnect.current = retryNow;
    const online = () => { if (!ready) retryNow(); };
    window.addEventListener("online", online);
    const keepalive = window.setInterval(() => {
      if (ready && socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ type: "ping" }));
    }, 20000);
    void connect();
    return () => {
      disposed = true;
      generation++;
      window.clearTimeout(retryTimer);
      window.clearTimeout(handshakeTimer);
      window.clearInterval(keepalive);
      window.removeEventListener("online", online);
      socket?.close();
      cleanupTerminal();
      reconnect.current = () => {};
    };
  }, [taskId, createTicket]);

  return <div className="flex min-h-0 flex-1 flex-col gap-2">
    <div className="flex h-6 items-center gap-1 text-caption text-muted-foreground">
      <p role="status">{status}</p>
      {interrupted && <Button size="icon-sm" variant="ghost" aria-label="Reconnect terminal" title="Reconnect terminal" onClick={() => reconnect.current()}>
        <RotateCw className="h-3.5 w-3.5" />
      </Button>}
      <p className="ml-auto truncate" aria-live="polite">{copyResult || (mouseTracking && !hasSelection ? `${forceSelectionKey()}+drag to select text` : "")}</p>
      {/* Keep focus in the terminal, so typing continues after a copy. */}
      <Button size="icon-sm" variant="ghost" aria-label="Copy selection" title="Copy selection" disabled={!hasSelection}
        onMouseDown={(event) => event.preventDefault()} onClick={() => copySelection.current()}>
        <Copy className="h-3.5 w-3.5" />
      </Button>
    </div>
    {error && <p role="alert" className="text-caption text-destructive">{error}</p>}
    <div ref={container} className="min-h-0 flex-1 overflow-hidden rounded-lg border border-border bg-surface-raised p-3 touch-pinch-zoom" aria-label="Agent terminal" />
  </div>;
}

// The modifier xterm accepts for selecting while the CLI tracks the mouse.
function forceSelectionKey() {
  return /Mac/.test(navigator.platform) ? "Option" : "Shift";
}

// xterm requires RGB/hex colors; Multica tokens may use OKLCH. Resolve through
// the browser's color engine so canvas text and the surrounding app agree.
function terminalTheme(element: HTMLElement): ITheme {
  const styles = getComputedStyle(element);
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 1;
  const context = canvas.getContext("2d", { willReadFrequently: true });
  const color = (token: string) => {
    const value = styles.getPropertyValue(token).trim();
    if (!context || !value) return undefined;
    context.clearRect(0, 0, 1, 1);
    context.fillStyle = value;
    context.fillRect(0, 0, 1, 1);
    const [r, g, b] = context.getImageData(0, 0, 1, 1).data;
    return `#${[r, g, b].map((channel) => channel!.toString(16).padStart(2, "0")).join("")}`;
  };
  return {
    background: color("--surface-raised"),
    foreground: color("--foreground"),
    cursor: color("--foreground"),
    cursorAccent: color("--surface-raised"),
    selectionBackground: color("--accent"),
    selectionForeground: color("--accent-foreground"),
  };
}
