import { expect, it } from "vitest";
import { PRODUCTION_CSP } from "./cspPolicy";
const checker = "../../../scripts/check-production-csp.mjs";
const { checkProductionCsp } = await import(checker);
const meta = `<meta http-equiv="Content-Security-Policy" content="${PRODUCTION_CSP}">`;
const script = '<script type="module" src="/assets/main.js"></script>';
const document = (head: string, body = "") => `<!doctype html><html><head>${head}</head><body>${body}</body></html>`;
it("accepts the exact policy before all executable and linked resources", () => {
  expect(() => checkProductionCsp(document(`${meta}<link rel="stylesheet" href="/assets/main.css">${script}`))).not.toThrow();
});
it("requires the policy to be inside head and before scripts and links", () => {
  expect(() => checkProductionCsp(document("", meta))).toThrow(/inside head/);
  expect(() => checkProductionCsp(document(script + meta))).toThrow(/precede/);
  expect(() => checkProductionCsp(document('<link rel="stylesheet" href="/early.css">' + meta))).toThrow(/precede/);
  expect(() => checkProductionCsp(meta + script)).toThrow(/head element/);
});
it("rejects inline script bodies even when a src attribute is present", () => {
  expect(() => checkProductionCsp(document(meta + '<script>alert(1)</script>'))).toThrow(/inline/);
  expect(() => checkProductionCsp(document(meta + '<script src="/main.js">alert(1)</script>'))).toThrow(/inline/);
});
it("does not count policy or script text inside HTML comments", () => {
  expect(() => checkProductionCsp(document(`<!-- ${meta}${script} -->${meta}${script}`))).not.toThrow();
  expect(() => checkProductionCsp(document(`<!-- ${meta} -->${script}`))).toThrow(/exactly one/);
});
