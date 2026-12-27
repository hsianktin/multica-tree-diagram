import { expect, it } from "vitest";
import { isReminderHidden, useProgressReminders } from "./progress-reminders";

it("hides a reminder for two weeks or until newer progress, and can be undone", () => {
  const day = 86_400_000;
  const { hide, show } = useProgressReminders.getState();
  hide("p", "monday", 0);
  const entry = useProgressReminders.getState().hidden.p;
  expect(isReminderHidden(entry, "monday", 14 * day - 1)).toBe(true);
  expect(isReminderHidden(entry, "monday", 14 * day)).toBe(false);
  expect(isReminderHidden(entry, "tuesday", day)).toBe(false);
  show("p");
  expect(useProgressReminders.getState().hidden).toEqual({});
  expect(isReminderHidden(undefined, "monday", 0)).toBe(false);
});
