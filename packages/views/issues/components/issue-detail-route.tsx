"use client";

import { useEffect, useRef } from "react";
import { useCanonicalIssue } from "@multica/core/issues/canonical-id";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { parseCommentHighlightHash } from "../../editor/utils/link-handler";
import { useNavigation } from "../../navigation";
import { IssueDetail, IssueDetailSkeleton, IssueNotFound } from "./issue-detail";

interface IssueDetailRouteProps {
  /**
   * Raw `/{ws}/issues/{segment}` parameter. Either a UUID (older links, and
   * anything the app itself linked before the issue row was in hand) or a
   * human-readable identifier such as `MUL-123`.
   */
  routeId: string;
  onDelete?: () => void;
}

/**
 * Rewrite `/{ws}/issues/{uuid}` to `/{ws}/issues/{identifier}` once the issue
 * is known, so ordinary issue URLs read as `MUL-123`. Pin share links retain
 * their UUID route for the visit.
 *
 * A replace, not a push: the UUID URL is the same page, and a history entry
 * for it would make Back bounce the user between two spellings of one issue.
 */
export function useCanonicalIssueUrl(
  routeId: string,
  identifier: string | undefined,
  hash = "",
) {
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const query = navigation.searchParams.toString();
  const canonicalHref = identifier ? `${paths.issueDetail(identifier)}${query ? "?" + query : ""}${hash}` : null;
  // `useWorkspacePaths()` and the navigation adapter are both rebuilt on
  // render, so this ref — not the dependency array — is what guarantees the
  // replace runs once per target instead of on every commit.
  const replacedRef = useRef<string | null>(null);
  // Pin share links address the UUID directly. Keep that route spelling for
  // this visit so canonicalization cannot remount a reader who has opened or
  // closed the dock while the identifier was resolving.
  const pinRouteRef = useRef<string | null>(null);

  useEffect(() => {
    if (navigation.searchParams.get("pins") === "1") pinRouteRef.current = routeId;
    else if (pinRouteRef.current !== routeId) pinRouteRef.current = null;
    if (pinRouteRef.current === routeId) {
      replacedRef.current = null;
      return;
    }
    if (!canonicalHref || routeId === identifier) {
      replacedRef.current = null;
      return;
    }
    if (replacedRef.current === canonicalHref) return;
    replacedRef.current = canonicalHref;
    navigation.replace(canonicalHref);
  }, [canonicalHref, identifier, routeId, navigation]);
}

export { parseCommentHighlightHash };

/**
 * Route-level wrapper around `IssueDetail` for `/{ws}/issues/{id}`.
 *
 * Two jobs the panel-embedded `IssueDetail` must not do:
 *  - resolve an identifier segment to the issue's UUID before rendering, so
 *    every cache key below stays UUID-keyed and realtime updates land (see
 *    `useCanonicalIssue`);
 *  - rewrite the address bar to the canonical identifier URL. That belongs to
 *    the route and only the route — the inbox renders `IssueDetail` in a side
 *    panel, where replacing the URL would navigate the user out of the inbox.
 */
export function IssueDetailRoute({ routeId, onDelete }: IssueDetailRouteProps) {
  const wsId = useWorkspaceId();
  const { canonicalId, issue, isResolving, notFound } = useCanonicalIssue(wsId, routeId);
  // From the adapter, not `window.location`: an in-app link changes the URL
  // after this route mounts and fires no `hashchange`.
  const { hash } = useNavigation();

  useCanonicalIssueUrl(routeId, issue?.identifier, hash);

  if (isResolving) return <IssueDetailSkeleton />;

  // Render not-found here rather than handing the unresolved segment down.
  // `IssueDetail` would mount a second observer on the query that just failed,
  // refetch it, and restart this component's resolve/remount cycle — an
  // unbounded request loop that never settles. See `CanonicalIssue.notFound`.
  if (notFound || !canonicalId) return <IssueNotFound showBackLink={!onDelete} />;

  return (
    <IssueDetail
      issueId={canonicalId}
      onDelete={onDelete}
      highlightCommentId={parseCommentHighlightHash(hash)}
      highlightActivityId={/^#activity-([A-Za-z0-9_-]+)$/.exec(hash)?.[1]}
    />
  );
}
