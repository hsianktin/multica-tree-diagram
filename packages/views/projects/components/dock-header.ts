import { clearWindowControls } from "../../layout/window-controls";

/** The preview's top bar, level with the page header beside it. */
export const DOCK_HEADER = "flex h-12 shrink-0 items-center border-b";
export const dockHeaderRef = clearWindowControls("calc(var(--spacing) * 1.5)");
