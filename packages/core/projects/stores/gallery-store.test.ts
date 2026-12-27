import { beforeEach, describe, expect, it } from "vitest";
import { useProjectGalleryStore } from "./gallery-store";

describe("useProjectGalleryStore", () => {
  beforeEach(() => useProjectGalleryStore.setState({ returnable: null }));

  it("remembers the project opened from the gallery until the gallery shows again", () => {
    useProjectGalleryStore.getState().setReturnable("p1");
    expect(useProjectGalleryStore.getState().returnable).toBe("p1");
    useProjectGalleryStore.getState().forgetReturn();
    expect(useProjectGalleryStore.getState().returnable).toBeNull();
  });
});
