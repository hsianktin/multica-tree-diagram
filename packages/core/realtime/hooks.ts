"use client";

import { useCallback, useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { restartProjectTreeRead } from "../projects/queries";
import type { WSEventType } from "../types";
import { useWS } from "./provider";

type EventHandler = (payload: unknown, actorId?: string, actorType?: string) => void;

/**
 * Hook that subscribes to a WebSocket event and calls the handler.
 * Automatically unsubscribes on cleanup.
 */
export function useWSEvent(event: WSEventType, handler: EventHandler) {
  const { subscribe } = useWS();

  useEffect(() => {
    const unsub = subscribe(event, handler);
    return unsub;
  }, [event, handler, subscribe]);
}

/**
 * Hook that registers a callback to run on WebSocket reconnection.
 * Useful for refetching component-local data after a network interruption.
 */
export function useWSReconnect(callback: () => void) {
  const { onReconnect } = useWS();

  useEffect(() => {
    const unsub = onReconnect(callback);
    return unsub;
  }, [callback, onReconnect]);
}

/**
 * Hook that keeps this connection subscribed to a server scope room while
 * mounted, e.g. ("project", projectId) for the proposition tree's Active
 * Front. The client re-joins the room after every reconnect.
 *
 * `onActive` runs whenever the server confirms the subscription: on mount
 * (including a remount after the scope was released) and after every
 * reconnect. Scoped events were not delivered while the room was not joined,
 * so a cached snapshot of the scope must be refetched there.
 */
export function useWSScope(scope: string, id: string | null | undefined, onActive?: () => void) {
  const { subscribeScope } = useWS();
  const onActiveRef = useRef(onActive);
  onActiveRef.current = onActive;

  useEffect(() => {
    if (!id) return;
    return subscribeScope(scope, id, () => onActiveRef.current?.());
  }, [scope, id, subscribeScope]);
}

/**
 * Keeps an open proposition tree live: joins the project's scope room, which
 * carries tree.front.updated, and refetches the tree whenever the server
 * confirms the room (on every mount and reconnect). The cached tree, or a
 * first read still in flight, may predate Front changes made while this
 * client held no room, such as runs that expired before the room was joined;
 * either way the confirmation starts a fresh read, and a read begun earlier
 * never settles. An event that lands during that read restarts it
 * (applyTreeFrontUpdatedToCache), so an older snapshot never overwrites a
 * newer event.
 */
export function useProjectTreeScope(wsId: string, projectId: string) {
  const qc = useQueryClient();
  const reconcile = useCallback(() => {
    void restartProjectTreeRead(qc, wsId, projectId);
  }, [qc, wsId, projectId]);
  useWSScope("project", projectId, reconcile);
}
