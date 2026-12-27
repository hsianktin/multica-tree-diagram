import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { renderWithI18n } from "../../test/i18n";
import { ProjectBranchDialog } from "./project-branch-dialog";

const mutate = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/projects/mutations", () => ({
  useCreatePropositionNode: () => ({ mutate, isPending: false, isError: false }),
}));

function dialog(status: string, parentId: string | null = null) {
  const parent = PropositionTreeSchema.parse({ nodes: [{
    id: "node", workspace_id: "ws", project_id: "p", title: "Pilot", status,
    relation_type: parentId ? "AND" : "ROOT", parent_node_id: parentId,
    created_at: "2026-12-12", updated_at: "2026-12-12",
  }] }).nodes[0]!;
  return <ProjectBranchDialog wsId="ws" projectId="p" parent={parent} onClose={vi.fn()} />;
}

it("creates an independent follow-up on a concluded root", async () => {
  const user = userEvent.setup();
  renderWithI18n(dialog("proved"));
  expect(screen.getAllByRole("radio")).toHaveLength(1);
  expect(screen.getByRole("radio", { name: /SUBSET.*root verdict/ })).toBeChecked();
  await user.type(screen.getByLabelText("Branch title"), "Follow-up");
  await user.click(screen.getByRole("button", { name: "Create branch" }));
  expect(mutate).toHaveBeenCalledWith(
    { parentId: "node", title: "Follow-up", summary: "", relationType: "SUBSET" },
    expect.anything(),
  );
});

it("keeps the draft and requires a new choice if the parent closes during editing", async () => {
  const user = userEvent.setup();
  const { rerender } = renderWithI18n(dialog("running"));
  expect(screen.getAllByRole("radio")).toHaveLength(4);
  expect(screen.getByRole("radio", { name: /SUBSET/ })).toBeChecked();
  await user.click(screen.getByRole("radio", { name: /AND/ }));
  await user.type(screen.getByLabelText("Branch title"), "Draft");
  const submit = screen.getByRole("button", { name: "Create branch" });
  expect(submit).toBeEnabled();
  rerender(dialog("refuted"));
  expect(submit).toBeDisabled();
  await user.click(screen.getByRole("radio", { name: /SUBSET/ }));
  expect(submit).toBeEnabled();
  expect(screen.getByLabelText("Branch title")).toHaveValue("Draft");
  rerender(dialog("pruned", "root"));
  expect(screen.queryByRole("radio")).toBeNull();
  expect(submit).toBeDisabled();
});
