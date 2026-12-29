import { describe, expect, it } from "vitest";
import { buildIdentityText } from "./aboutBuildIdentity";

describe("buildIdentityText", () => {
  it("renders the executable identity without inventing missing values", () => {
    expect(
      buildIdentityText({
        productName: "Novera",
        version: "1.2.3",
        commit: "abc123",
        buildDate: "2026-07-17T10:00:00Z",
        channel: "stable",
        dirty: false,
        goVersion: "go1.27.0",
        wailsVersion: "v3.0.0-beta.15",
      }),
    ).toBe("Novera 1.2.3 · stable · commit abc123 · built 2026-07-17T10:00:00Z");
  });

  it("marks locally modified builds", () => {
    expect(
      buildIdentityText({
        productName: "Novera",
        version: "0.1.0-dev",
        commit: "unknown",
        buildDate: "unknown",
        channel: "development",
        dirty: true,
        goVersion: "go1.27.0",
        wailsVersion: "v3.0.0-beta.15",
      }),
    ).toBe("Novera 0.1.0-dev · development · commit unknown, locally modified");
  });
});
