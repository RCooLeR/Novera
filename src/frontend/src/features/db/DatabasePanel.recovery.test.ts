// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import DatabasePanel from "./DatabasePanel";

const mocks = vi.hoisted(() => ({ state: {} as Record<string, unknown>, load: vi.fn(), save: vi.fn() }));
vi.mock("../../state/store", () => ({ useStore: Object.assign((select: (state: unknown) => unknown) => select(mocks.state), { getState: () => mocks.state }) }));
vi.mock("../../api/services", () => ({ Db: {}, errMessage: String }));
vi.mock("@wailsio/runtime", () => ({ Dialogs: {} }));
let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  mocks.load.mockReset().mockResolvedValue(undefined);
  mocks.save.mockReset().mockResolvedValue(null);
  mocks.state = { dbProfiles: [{ id: "fixture", name: "Fixture", kind: "postgres", secretRef: "fixture-ref", host: "localhost", port: 5432, database: "fixture", user: "fixture", sslMode: "", file: "" }], dbCredentialStatuses: {}, dbTables: [], loadDbProfiles: mocks.load, saveDbProfile: mocks.save, status: { message: "Save refused" } };
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
});
afterEach(async () => { await act(async () => root.unmount()); host.remove(); vi.unstubAllGlobals(); });
const button = (label: string) => [...host.querySelectorAll("button")].find((item) => item.textContent?.trim() === label)!;
async function render() { await act(async () => root.render(createElement(DatabasePanel, { visible: true }))); }
it("offers a bounded retry after saved connections fail to refresh", async () => {
  mocks.state.dbError = "Refresh failed";
  await render();
  await act(async () => button("Retry").click());
  expect(mocks.load).toHaveBeenCalledTimes(2);
});
it("explains failed saves and password re-entry in the connection form", async () => {
  await render();
  await act(async () => host.querySelector<HTMLButtonElement>('button[title="Edit"]')!.click());
  const password = host.querySelector<HTMLInputElement>('input[type="password"]')!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(password, "fixture-password");
    password.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => button("Save").click());
  expect(password.value).toBe("");
  expect(host.querySelector('[role="alert"]')?.textContent).toContain("Save refused Enter the password again");
});
it("explains why SQLite conversion needs explicit password removal", async () => {
  await render();
  await act(async () => host.querySelector<HTMLButtonElement>('button[title="Edit"]')!.click());
  await act(async () => { const select = host.querySelector("select")!; select.value = "sqlite"; select.dispatchEvent(new Event("change", { bubbles: true })); });
  expect(host.textContent).toContain("Select “Remove saved password on save”");
  expect(button("Save").disabled).toBe(true);
});
