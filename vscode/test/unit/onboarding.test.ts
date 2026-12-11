import { test } from "node:test";
import * as assert from "node:assert/strict";
import { ApiError, type ApiClient } from "../../src/api";
import {
  CUSTOM_ENDPOINT,
  CUSTOM_VENDOR_VALUE,
  OnboardCancelled,
  runOnboarding,
  slugifyVendor,
  type InputOptions,
  type OnboardUI,
} from "../../src/onboarding";

// The backend's configuration API as the wizard sees it: records every write.
function fakeApi() {
  const calls: Array<{ method: string; args: unknown[] }> = [];
  const vendors = [
    { id: "alpha", display_name: "Alpha", has_api_key: false, endpoint_ids: ["official"] },
    { id: "beta", display_name: "Beta", has_api_key: false, endpoint_ids: ["eu", "us"] },
  ];
  const endpoints: Record<string, Record<string, { display_name: string; default_model: string; models: string[]; protocol?: string; base_url?: string }>> = {
    alpha: { official: { display_name: "Alpha Official", default_model: "alpha-1", models: ["alpha-1", "alpha-2"] } },
    beta: {
      eu: { display_name: "Beta EU", default_model: "b-1", models: ["b-1"] },
      us: { display_name: "Beta US", default_model: "b-2", models: ["b-2"] },
    },
  };
  const active = { vendor: "", endpoint: "", model: "" };
  const client = {
    calls,
    active,
    async getVendors() {
      calls.push({ method: "getVendors", args: [] });
      return vendors.map((v) => ({ ...v }));
    },
    async getEndpoints(vendor: string) {
      calls.push({ method: "getEndpoints", args: [vendor] });
      return endpoints[vendor] ?? {};
    },
    async getEndpoint(vendor: string, endpoint: string) {
      return endpoints[vendor][endpoint];
    },
    async addVendor(name: string, displayName: string, apiKey: string) {
      calls.push({ method: "addVendor", args: [name, displayName, apiKey] });
      vendors.push({ id: name, display_name: displayName, has_api_key: Boolean(apiKey), endpoint_ids: [] });
      endpoints[name] = {};
      return { status: "ok", vendor: name };
    },
    async addEndpoint(vendor: string, name: string, protocol: string, baseUrl: string, apiKey: string) {
      calls.push({ method: "addEndpoint", args: [vendor, name, protocol, baseUrl, apiKey] });
      endpoints[vendor][name] = { display_name: name, default_model: "", models: [], protocol, base_url: baseUrl };
      return { status: "ok", endpoint: name };
    },
    async setEndpointAPIKey(vendor: string, endpoint: string, apiKey: string) {
      calls.push({ method: "setEndpointAPIKey", args: [vendor, endpoint, apiKey] });
      return { status: "ok" };
    },
    async setActive(vendor: string, endpoint: string, model: string) {
      calls.push({ method: "setActive", args: [vendor, endpoint, model] });
      Object.assign(active, { vendor, endpoint, model });
      return { vendor, endpoint, model };
    },
  };
  return client as unknown as ApiClient & { calls: typeof calls; active: typeof active };
}

type Step = "pick" | "pickOrType" | "input";
interface Reply {
  step: Step;
  value: string | undefined;
}

/** A UI that answers from a script and fails on any question the script did not expect. */
function scriptedUi(script: Reply[]): OnboardUI & { questions: string[] } {
  const questions: string[] = [];
  let index = 0;
  const next = (step: Step, title: string): string | undefined => {
    const reply = script[index];
    if (!reply) throw new Error(`unexpected ${step} "${title}": the script is exhausted`);
    if (reply.step !== step) throw new Error(`"${title}": expected a ${reply.step} answer, got a ${step} question`);
    index++;
    questions.push(title);
    return reply.value;
  };
  return {
    questions,
    pick: async (title: string) => next("pick", title),
    pickOrType: async (title: string) => next("pickOrType", title),
    input: async (title: string, _placeholder: string, _options?: InputOptions) => next("input", title),
    withProgress: <T>(_title: string, fn: () => Promise<T>) => fn(),
  };
}

const writes = (api: { calls: Array<{ method: string; args: unknown[] }> }) => api.calls.filter((c) => c.method !== "getVendors" && c.method !== "getEndpoints" && c.method !== "getEndpoint");

test("built-in provider: key, then model; the selection is what ggcode activates", async () => {
  const api = fakeApi();
  const ui = scriptedUi([
    { step: "pick", value: "alpha" },
    { step: "input", value: " sk-secret-1 " },
    { step: "pickOrType", value: "alpha-2" },
  ]);
  const result = await runOnboarding(api, ui);
  assert.deepEqual(result, { vendor: "alpha", endpoint: "official", model: "alpha-2", displayName: "Alpha", custom: false });
  assert.deepEqual(writes(api), [
    { method: "setEndpointAPIKey", args: ["alpha", "official", "sk-secret-1"] },
    { method: "setActive", args: ["alpha", "official", "alpha-2"] },
  ]);
});

test("a provider with several endpoints asks which one", async () => {
  const api = fakeApi();
  const ui = scriptedUi([
    { step: "pick", value: "beta" },
    { step: "pick", value: "us" },
    { step: "input", value: "sk-2" },
    { step: "pickOrType", value: "b-2" },
  ]);
  const result = await runOnboarding(api, ui);
  assert.equal(result.endpoint, "us");
  assert.deepEqual(result, { vendor: "beta", endpoint: "us", model: "b-2", displayName: "Beta", custom: false });
});

test("an empty key keeps whatever is stored (keyless or already configured endpoints)", async () => {
  const api = fakeApi();
  const ui = scriptedUi([
    { step: "pick", value: "alpha" },
    { step: "input", value: "" },
    { step: "pickOrType", value: "alpha-1" },
  ]);
  await runOnboarding(api, ui);
  assert.deepEqual(writes(api), [{ method: "setActive", args: ["alpha", "official", "alpha-1"] }]);
});

test("dismissing at any step cancels without writing anything", async () => {
  for (const [script, step] of [
    [[{ step: "pick" as const, value: undefined }], "vendor"],
    [[{ step: "pick" as const, value: "beta" }, { step: "pick" as const, value: undefined }], "endpoint"],
    [[{ step: "pick" as const, value: "alpha" }, { step: "input" as const, value: undefined }], "api key"],
    [[{ step: "pick" as const, value: "alpha" }, { step: "input" as const, value: "k" }, { step: "pickOrType" as const, value: undefined }], "model"],
    [[{ step: "pick" as const, value: "alpha" }, { step: "input" as const, value: "k" }, { step: "pickOrType" as const, value: "   " }], "model"],
  ] as Array<[Reply[], string]>) {
    const api = fakeApi();
    await assert.rejects(runOnboarding(api, scriptedUi(script)), (err: unknown) => err instanceof OnboardCancelled && err.step === step);
    assert.deepEqual(writes(api), [], `nothing may be written when cancelled at ${step}`);
  }
});

test("custom provider: vendor, endpoint, key, model - then selected", async () => {
  const api = fakeApi();
  const ui = scriptedUi([
    { step: "pick", value: CUSTOM_VENDOR_VALUE },
    { step: "input", value: "" }, // a blank name is asked again
    { step: "input", value: "My Company Gateway" },
    { step: "pick", value: "anthropic" },
    { step: "input", value: "https://llm.corp.example/api" },
    { step: "input", value: "sk-corp" },
    { step: "pickOrType", value: "claude-sonnet-5" },
  ]);
  const result = await runOnboarding(api, ui);
  assert.equal(result.vendor, "my-company-gateway");
  assert.equal(result.endpoint, CUSTOM_ENDPOINT);
  assert.equal(result.model, "claude-sonnet-5");
  assert.equal(result.custom, true);
  assert.deepEqual(writes(api), [
    { method: "addVendor", args: ["my-company-gateway", "My Company Gateway", "sk-corp"] },
    { method: "addEndpoint", args: ["my-company-gateway", "default", "anthropic", "https://llm.corp.example/api", "sk-corp"] },
    { method: "setActive", args: ["my-company-gateway", "default", "claude-sonnet-5"] },
  ]);
});

test("a custom provider named like an existing one gets a unique id", async () => {
  const api = fakeApi();
  const ui = scriptedUi([
    { step: "pick", value: CUSTOM_VENDOR_VALUE },
    { step: "input", value: "ALPHA" },
    { step: "pick", value: "openai" },
    { step: "input", value: "http://127.0.0.1:8080/v1" },
    { step: "input", value: "" }, // keyless local server
    { step: "pickOrType", value: "local-model" },
  ]);
  const result = await runOnboarding(api, ui);
  assert.equal(result.vendor, "alpha-2");
});

test("slugifyVendor matches the CLI's vendor id rules", () => {
  assert.equal(slugifyVendor("My 公司 Gateway", []), "my-gateway");
  assert.equal(slugifyVendor("---", []), "custom");
  assert.equal(slugifyVendor("Acme", ["acme", "acme-2"]), "acme-3");
});

test("a backend error is surfaced, not mistaken for a cancellation", async () => {
  const api = fakeApi();
  api.getEndpoints = async (): Promise<never> => {
    throw new ApiError("backend gone", 500, "/api/vendors/alpha/endpoints");
  };
  const ui = scriptedUi([
    { step: "pick", value: "alpha" },
    { step: "input", value: "k" },
  ]);
  // The failure happens after the key prompt (getEndpoint) or before; either way it is an ApiError.
  await assert.rejects(runOnboarding(api, ui), (err: unknown) => err instanceof ApiError);
});
