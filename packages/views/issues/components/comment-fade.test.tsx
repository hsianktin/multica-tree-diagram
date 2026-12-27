import { StrictMode } from "react";
import { render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import { CommentArrivals, fadeBeforeDelete } from "./comment-fade";

function comment(id: string): TimelineEntry {
  return { id, created_at: id, type: "comment", actor_id: "a", actor_type: "agent" };
}

function message() {
  const row = document.createElement("li");
  const body = row.appendChild(document.createElement("div"));
  body.dataset.messageRole = "agent";
  const animate = vi.fn();
  body.animate = animate;
  return { row, body, animate };
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("comment fades", () => {
  it("fades only arrivals beyond the loaded timeline, even across folds, paging and rollback", () => {
    const { row, animate } = message();
    const findRow = vi.fn(() => row);
    const view = (timeline: TimelineEntry[], key = "issue") => (
      <StrictMode>
        <CommentArrivals key={key} timeline={timeline} findRow={findRow} />
      </StrictMode>
    );
    const a = comment("1"), b = comment("2"), c = comment("3");
    const { rerender } = render(view([b]));
    rerender(view([a, b]));
    rerender(view([a, { ...b, content: "streamed edit" }]));
    expect(findRow).not.toHaveBeenCalled();

    rerender(view([a, b, { ...c, parent_id: b.id }, { ...comment("4"), type: "activity" }]));
    expect(findRow).toHaveBeenCalledExactlyOnceWith(c.id);
    expect(animate).toHaveBeenCalledWith([{ opacity: 0 }, { opacity: 1 }], expect.anything());
    rerender(view([a, b]));
    rerender(view([a, b, c]));
    findRow.mockReturnValueOnce(document.createElement("li"));
    rerender(view([c, comment("5")]));
    rerender(view([c, comment("5")]));
    rerender(view([comment("6")], "other"));
    expect(animate).toHaveBeenCalledTimes(1);
  });

  it("allows the first live message after an empty history", () => {
    const { row, animate } = message();
    const findRow = () => row;
    const { rerender } = render(<CommentArrivals timeline={[]} findRow={findRow} />);
    rerender(<CommentArrivals timeline={[comment("1")]} findRow={findRow} />);
    expect(animate).toHaveBeenCalledTimes(1);
  });

  it("keeps a confirmed deletion inert through exit and restores a surviving row", async () => {
    const { body, animate } = message();
    const remove = vi.fn();
    const cancel = vi.fn();
    let finish!: () => void;
    animate.mockReturnValue({ finished: new Promise<void>((resolve) => { finish = resolve; }), cancel });
    const deleting = fadeBeforeDelete(body, remove);
    expect(animate).toHaveBeenCalledWith([{ opacity: 1 }, { opacity: 0 }], expect.objectContaining({ fill: "forwards" }));
    expect(body.inert).toBe(true);
    expect(remove).not.toHaveBeenCalled();
    finish();
    await deleting;
    expect(remove).toHaveBeenCalledTimes(1);
    expect(body.inert).toBe(false);
    expect(cancel).toHaveBeenCalledOnce();
  });

  it("never loses a confirmed action if the animation stalls", async () => {
    vi.useFakeTimers();
    const { body, animate } = message();
    animate.mockReturnValue({ finished: new Promise(() => {}), cancel: vi.fn() });
    const remove = vi.fn();
    const deleting = fadeBeforeDelete(body, remove);
    await vi.advanceTimersByTimeAsync(250);
    await deleting;
    expect(remove).toHaveBeenCalledOnce();
  });

  it("honors reduced motion immediately in both directions", () => {
    const { body, row, animate } = message();
    vi.spyOn(window, "matchMedia").mockReturnValue({ matches: true } as MediaQueryList);
    const findRow = () => row;
    const { rerender } = render(<CommentArrivals timeline={[]} findRow={findRow} />);
    rerender(<CommentArrivals timeline={[comment("1")]} findRow={findRow} />);
    const remove = vi.fn();
    void fadeBeforeDelete(body, remove);
    expect(remove).toHaveBeenCalledOnce();
    expect(animate).not.toHaveBeenCalled();
  });
});
