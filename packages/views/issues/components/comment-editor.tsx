"use client";

import { forwardRef } from "react";
import { ContentEditor, type ContentEditorProps, type ContentEditorRef } from "../../editor";
import { useMentionConversations } from "../hooks/use-mention-conversations";

/**
 * The editor of every comment composer. Its `@` picker also offers the
 * conversations a comment can be sent to, which only comments support.
 */
export const CommentEditor = forwardRef<ContentEditorRef, ContentEditorProps>(
  function CommentEditor(props, ref) {
    const mentionConversations = useMentionConversations();
    return <ContentEditor ref={ref} {...props} mentionConversations={mentionConversations} />;
  },
);
