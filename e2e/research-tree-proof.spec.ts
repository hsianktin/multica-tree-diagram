import { expect, test, type Page } from "@playwright/test";
import { TestApiClient } from "./fixtures";

async function fixture(page: Page) {
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`proof-${suffix}@multica.ai`, "Researcher");
  const workspace = await api.ensureWorkspace("Proof review", `proof-${suffix}`);
  await api.markUserOnboarded();
  const project = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Proof review", mode: "research" }) });
  expect(project.status).toBe(201);
  const { id: projectId } = await project.json();
  const endpoint = `/api/projects/${projectId}`;
  const node = async (title: string, parent?: string): Promise<string> => {
    const path = parent ? `${endpoint}/nodes/${parent}/branches` : `${endpoint}/nodes`;
    const response = await api.authedFetch(path, { method: "POST", body: JSON.stringify({ title, relation_type: parent ? "SUBSET" : "ROOT" }) });
    expect(response.status).toBe(201);
    return (await response.json()).node.id;
  };
  const saveProof = async (id: string, input: object) => {
    const response = await api.authedFetch(`${endpoint}/nodes/${id}/proof`, { method: "PUT", body: JSON.stringify(input) });
    expect(response.status, await response.text()).toBe(204);
  };
  await page.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
    localStorage.setItem("i18nextLng", "en");
  }, api.getToken());
  return {
    node, saveProof, url: `/${workspace.slug}/projects/${projectId}?view=tree&node=`,
    dispose: () => api.authedFetch(endpoint, { method: "DELETE" }),
  };
}

test("reviews grouped premises and displays delivery independently in Research Tree", async ({ page }) => {
  test.setTimeout(180_000);
  await page.setViewportSize({ width: 1440, height: 950 });
  const duplicateKeys: string[] = [];
  page.on("console", (message) => {
    if (message.text().includes("Encountered two children with the same key")) duplicateKeys.push(message.text());
  });
  const { node, saveProof, url, dispose } = await fixture(page);
  try {
    const root = await node("Research goal");
    const theory = await node("Theory", root);
    const premise = await node("Boundary lemma", theory);
    const assumption = await node("H1", root);
    const result = await node("Phase diagram", root);
    const manuscript = await node("Manuscript draft", root);
    await saveProof(premise, { kind: "claim", arguments: [{ review: "checked", premise_ids: [] }] });
    await saveProof(assumption, { kind: "assumption", is_assumed: true });
    const overview = page.getByRole("tab", { name: "Overview & scheduling" });
    const proof = page.getByRole("region", { name: "Proof and delivery" });
    const card = (id: string) => page.locator(`[data-proposition-id="${id}"]`);
    await page.goto(url + result);
    await overview.click({ timeout: 90_000 });
    await proof.getByRole("button", { name: "Edit proof or delivery" }).click();
    await proof.getByRole("button", { name: "Add proof path" }).click();
    for (const id of [premise, assumption]) {
      await proof.getByLabel("Premises", { exact: true }).selectOption(id);
    }
    await proof.getByLabel("Argument review").selectOption("checked");
    await proof.getByRole("button", { name: "Save", exact: true }).click();
    await expect(proof.getByText("Conditional on H1", { exact: true })).toBeVisible();
    await expect(page.getByRole("img", { name: "Boundary lemma → Phase diagram (proof premise)" })).toHaveAttribute("marker-end", /^url/);
    await expect(card(result)).toHaveAttribute("data-proof-status", "conditional");

    await saveProof(premise, { base_revision: 1, kind: "claim", arguments: [{ review: "gap", premise_ids: [] }] });
    await page.reload();
    await overview.click();
    await expect(proof.getByText("Missing premises", { exact: true })).toBeVisible();
    await expect(card(result)).toHaveAttribute("data-proof-status", "open");

    await page.goto(url + manuscript);
    await overview.click();
    await proof.getByRole("button", { name: "Edit proof or delivery" }).click();
    await proof.getByLabel("Node kind").selectOption("manuscript");
    await proof.getByLabel("Delivery status").selectOption("done");
    await proof.getByRole("button", { name: "Save", exact: true }).click();
    await expect(proof.getByText("Manuscript · Delivered", { exact: true })).toBeVisible();
    await expect(card(manuscript)).toHaveAttribute("data-proof-status", "done");
    expect(duplicateKeys).toEqual([]);
  } finally {
    await dispose();
  }
});

test("saving and removing a proof premise updates the force layout", async ({ page }) => {
  test.setTimeout(240_000);
  await page.setViewportSize({ width: 1440, height: 950 });
  const { node, saveProof, url, dispose } = await fixture(page);
  try {
    const root = await node("Research goal");
    const hypothesis = await node("Hypothesis", root);
    const premise = await node("Lemma", root);
    const result = await node("Theorem", root);
    await saveProof(premise, { kind: "claim", arguments: [{ review: "unchecked", premise_ids: [hypothesis] }] });

    const proof = page.getByRole("region", { name: "Proof and delivery" });
    const graph = page.getByRole("region", { name: "Proposition tree", exact: true });
    const card = (id: string) => graph.locator(`[data-proposition-id="${id}"]`);
    const position = (id: string) => card(id).evaluate((element) => ({
      x: parseFloat(element.parentElement!.style.left), y: parseFloat(element.parentElement!.style.top),
      width: (element as HTMLElement).offsetWidth, height: (element as HTMLElement).offsetHeight,
    }));
    const arrow = graph.getByRole("img", { name: "Lemma → Theorem (proof premise)", exact: true });
    const allPositions = () => graph.locator("[data-proposition-container]").evaluateAll(elements =>
      elements.map(element => {
        const card = element as HTMLElement;
        return { id: card.dataset.propositionContainer, x: parseFloat(card.style.left), y: parseFloat(card.style.top) };
      }).sort((a, b) => (a.id ?? "").localeCompare(b.id ?? "")));
    const waitForSettledGraph = async () => {
      await expect(graph.locator("[data-proposition-container]").first()).toBeVisible();
      await expect(graph.locator("[data-graph-layer]")).not.toHaveAttribute("data-simulating", "", { timeout: 30_000 });
      await expect.poll(() => graph.locator("[data-proposition-container]").evaluateAll(elements =>
        elements.every(element => !(element as HTMLElement).style.transform)), { timeout: 30_000 }).toBe(true);
    };
    const assertDirection = async () => {
      await expect(arrow).toHaveAttribute("marker-end", /^url/);
      await waitForSettledGraph();
      const [start, end] = await arrow.evaluate((element) => {
        const path = element as unknown as SVGPathElement;
        return [path.getPointAtLength(0), path.getPointAtLength(path.getTotalLength())].map(({ x, y }) => ({ x, y }));
      });
      const boundary = (point: { x: number; y: number }, box: Awaited<ReturnType<typeof position>>) =>
        Math.hypot(point.x - box.x - box.width / 2, point.y - box.y - box.height / 2) / (box.width / 2);
      expect(boundary(start!, await position(premise))).toBeCloseTo(1, 4);
      expect(boundary(end!, await position(result))).toBeCloseTo(1, 4);
    };

    await page.goto(url + result);
    await page.getByRole("tab", { name: "Overview & scheduling" }).click({ timeout: 90_000 });
    await waitForSettledGraph();
    const initialPosition = await position(result);
    const initialCoordinates = await allPositions();
    await expect(arrow).toHaveCount(0);
    const edit = proof.getByRole("button", { name: "Edit proof or delivery" });
    const save = proof.getByRole("button", { name: "Save", exact: true });
    await edit.click();
    await proof.getByRole("button", { name: "Add proof path" }).click();
    await proof.getByLabel("Premises", { exact: true }).selectOption(premise);
    await save.click();
    await assertDirection();
    const addedPosition = await position(result);
    const addedCoordinates = await allPositions();
    expect(addedPosition).not.toEqual(initialPosition);

    await page.goto(url.replace("&node=", ""));
    await assertDirection();
    expect(await position(result)).toEqual(addedPosition);
    expect(await allPositions()).toEqual(addedCoordinates);
    await page.goto(url + result);
    await page.getByRole("tab", { name: "Overview & scheduling" }).click();
    await edit.click();
    await proof.getByRole("button", { name: "Remove premise Lemma" }).click();
    await save.click();
    await expect(arrow).toHaveCount(0);
    await waitForSettledGraph();
    await expect.poll(() => position(result)).toEqual(initialPosition);
    expect(await allPositions()).toEqual(initialCoordinates);

    await page.reload();
    await waitForSettledGraph();
    await expect.poll(() => position(result)).toEqual(initialPosition);
    expect(await allPositions()).toEqual(initialCoordinates);
    console.log("PROOF_REOPEN", JSON.stringify({ initialPosition, addedPosition, removedPosition: await position(result), exactCoordinates: true, nodes: initialCoordinates.length }));
    await expect(arrow).toHaveCount(0);
  } finally {
    await dispose();
  }
});
