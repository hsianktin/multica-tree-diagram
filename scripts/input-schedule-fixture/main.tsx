import React, { useState, useRef } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiClient, setApiInstance, api } from "../../packages/core/api";
import { I18nProvider } from "../../packages/core/i18n/react";
import { ContentEditor, type ContentEditorRef } from "../../packages/views/editor/content-editor";
import { WorkspaceSlugProvider } from "../../packages/core/paths";
import { RESOURCES } from "../../packages/views/locales";
import { useCommentTriggerPreview } from "../../packages/views/issues/hooks/use-comment-trigger-preview";
import { CommentTriggerChips } from "../../packages/views/issues/components/comment-trigger-chips";
import { IssueInputScheduleHint } from "../../packages/views/issues/components/issue-input-schedule-hint";
import "../../apps/web/app/globals.css";
const params = new URLSearchParams(location.search);
const issueId = params.get("issue")!;
const agentId = params.get("agent")!;
setApiInstance(new ApiClient(params.get("api")!));
function Fixture() {
  const [content, setContent] = useState("");
  const editor = useRef<ContentEditorRef>(null);
  const [saved, setSaved] = useState(false);
  const preview = useCommentTriggerPreview({ issueId, content });
  return <main className="mx-auto max-w-3xl space-y-6 p-8">
    <h1 className="text-title font-semibold">Schedule an agent input</h1>
    <p className="text-body text-muted-foreground">Mention the agent, then add a delay or a timestamp.</p>
    <button onClick={() => setContent("[@Codex](mention://agent/" + agentId + ") #+5h Review the issue after the usage window recovers.")}>Mention Codex with a 5h delay</button>
    <div className="h-36 overflow-y-auto rounded-md border p-3"><ContentEditor ref={editor} value={content} onUpdate={(value) => setContent(value)} placeholder="Write a comment" /></div>
    <button onClick={() => setContent("[@Codex](mention://agent/" + agentId + ") #+invalid")}>Use invalid delay</button>
    <CommentTriggerChips agents={preview.agents} blocked={preview.blocked} scheduleError={preview.scheduleError} draftContent={content} suppressedAgentIds={new Set()} onToggle={() => {}} />
    <button disabled={!content || !!preview.scheduleError} onClick={async () => { await api.createComment(issueId, editor.current?.getMarkdown() ?? content); setSaved(true); }}>Send comment</button>
    {saved ? <p role="status">Saved as delayed input</p> : null}
    <section className="space-y-2 border-t pt-4"><h2 className="text-body font-medium">Issue description preview</h2><IssueInputScheduleHint content={content} /></section>
  </main>;
}
createRoot(document.getElementById("root")!).render(<I18nProvider locale="en" resources={RESOURCES}><QueryClientProvider client={new QueryClient()}><WorkspaceSlugProvider slug="fixture"><Fixture /></WorkspaceSlugProvider></QueryClientProvider></I18nProvider>);
