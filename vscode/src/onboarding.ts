// First-run provider setup. Pure logic: every interaction goes through the
// OnboardUI interface (VS Code supplies QuickPick/InputBox), every write goes
// through the backend's configuration API, so what this wizard leaves on disk
// is a standard ggcode config - the same files and code paths `ggcode onboard`
// uses - readable by the CLI, the TUI and the daemon.
//
// Nothing is written until every question is answered: dismissing the wizard
// at any point leaves the machine exactly as it was.
import { ApiClient, ApiError, type VendorSummary } from "./api";

export interface PickItem {
  label: string;
  description?: string;
  detail?: string;
  value: string;
}

export interface InputOptions {
  password?: boolean;
  value?: string;
  prompt?: string;
}

export interface OnboardUI {
  /** Choose one of `items`; undefined when dismissed. */
  pick(title: string, placeholder: string, items: PickItem[]): Promise<string | undefined>;
  /**
   * Choose one of `items` or accept the typed text as the value. The UI shows
   * `typedItem` (whose value it fills with the typed text) whenever the typed
   * text is not one of `items`.
   */
  pickOrType(title: string, placeholder: string, items: PickItem[], typedItem: PickItem): Promise<string | undefined>;
  /** Free text; undefined when dismissed (an empty string is a deliberate "skip"). */
  input(title: string, placeholder: string, options?: InputOptions): Promise<string | undefined>;
  withProgress<T>(title: string, fn: () => Promise<T>): Promise<T>;
}

export class OnboardCancelled extends Error {
  constructor(readonly step: string) {
    super(`onboarding cancelled at "${step}"`);
    this.name = "OnboardCancelled";
  }
}

export interface OnboardResult {
  vendor: string;
  endpoint: string;
  model: string;
  displayName: string;
  custom: boolean;
}

export const CUSTOM_VENDOR_VALUE = "__custom__";
export const CUSTOM_ENDPOINT = "default";

const USE_TYPED: PickItem = { label: "Use the typed model id", description: "", value: "" };

export const PROTOCOLS: PickItem[] = [
  { label: "OpenAI-compatible (Chat Completions)", description: "most providers and gateways", value: "openai" },
  { label: "Anthropic Messages", value: "anthropic" },
  { label: "OpenAI Responses", value: "openai-responses" },
  { label: "Gemini", value: "gemini" },
];

const KEY_PROMPT = "Stored in ggcode's keys.env on this machine - never in VS Code settings";

const cancel = (step: string): OnboardCancelled => new OnboardCancelled(step);

/** Mirrors sanitizeVendorID in cmd/ggcode/onboard.go; unique against `taken`. */
export function slugifyVendor(name: string, taken: string[]): string {
  let base = name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");
  if (!base) base = "custom";
  let id = base;
  for (let n = 2; taken.includes(id); n++) id = `${base}-${n}`;
  return id;
}

async function requiredText(ui: OnboardUI, step: string, title: string, placeholder: string): Promise<string> {
  for (;;) {
    const value = await ui.input(title, placeholder);
    if (value === undefined) throw cancel(step);
    const trimmed = value.trim();
    if (trimmed) return trimmed;
  }
}

function describe(err: unknown): string {
  if (err instanceof ApiError) return `${err.message} (${err.path})`;
  return err instanceof Error ? err.message : String(err);
}

async function pickModel(ui: OnboardUI, title: string, placeholder: string, items: PickItem[], step: string): Promise<string> {
  const chosen = await ui.pickOrType(title, placeholder, items, USE_TYPED);
  if (chosen === undefined || !chosen.trim()) throw cancel(step);
  return chosen.trim();
}

/** Everything the wizard needs to ask before it may write anything. */
interface Plan {
  vendor: string;
  endpoint: string;
  model: string;
  displayName: string;
  /** Present for a provider that does not exist yet: vendor + endpoint to create. */
  create?: { protocol: string; baseUrl: string; apiKey: string };
  /** A key typed for an endpoint that already exists. */
  apiKeyToSave?: string;
}

export async function runOnboarding(api: ApiClient, ui: OnboardUI): Promise<OnboardResult> {
  const vendors = (await api.getVendors()).filter((v) => v.endpoint_ids.length > 0);
  const vendorItems: PickItem[] = vendors
    .map((v) => ({
      label: v.display_name || v.id,
      description: v.id,
      detail: v.has_api_key ? "API key already stored" : undefined,
      value: v.id,
    }))
    .sort((a, b) => a.label.localeCompare(b.label));
  vendorItems.push({
    label: "Custom provider...",
    description: "any OpenAI-compatible or Anthropic endpoint",
    detail: "A base URL and API key you have access to (company gateway, local server)",
    value: CUSTOM_VENDOR_VALUE,
  });

  const vendorChoice = await ui.pick("ggcode: choose your model provider", "Select a provider", vendorItems);
  if (vendorChoice === undefined) throw cancel("vendor");

  let plan: Plan;
  if (vendorChoice === CUSTOM_VENDOR_VALUE) {
    const displayName = await requiredText(ui, "custom name", "ggcode: name this provider", "For example: Company Gateway");
    const vendor = slugifyVendor(displayName, vendors.map((v) => v.id));
    const protocol = await ui.pick("ggcode: API protocol", "Select the protocol the endpoint speaks", PROTOCOLS);
    if (protocol === undefined) throw cancel("custom protocol");
    const baseUrl = await requiredText(ui, "custom base url", "ggcode: base URL", "https://api.example.com/v1");
    const key = await ui.input("ggcode: API key", "Paste the API key (leave empty for a keyless or local endpoint)", {
      password: true,
      prompt: KEY_PROMPT,
    });
    if (key === undefined) throw cancel("custom api key");
    const model = await pickModel(
      ui,
      `ggcode: model id (${displayName})`,
      "Type the model id the endpoint serves, for example gpt-4.1-mini",
      [],
      "custom model",
    );
    plan = { vendor, endpoint: CUSTOM_ENDPOINT, model, displayName, create: { protocol, baseUrl, apiKey: key.trim() } };
  } else {
    const vendor = vendorChoice;
    const summary: VendorSummary | undefined = vendors.find((v) => v.id === vendor);
    const displayName = summary?.display_name || vendor;

    const endpoints = await api.getEndpoints(vendor);
    const endpointIds = Object.keys(endpoints).sort();
    if (endpointIds.length === 0) throw new Error(`Provider "${vendor}" has no endpoints to configure`);
    const endpointItems: PickItem[] = endpointIds.map((id) => ({
      label: endpoints[id].display_name || id,
      description: endpoints[id].display_name ? id : undefined,
      value: id,
    }));
    const chosenEndpoint =
      endpointIds.length === 1
        ? endpointIds[0]
        : await ui.pick(`ggcode: choose an endpoint for ${displayName}`, "Select an endpoint", endpointItems);
    if (chosenEndpoint === undefined) throw cancel("endpoint");
    const endpoint = chosenEndpoint;

    const hasKey = summary?.has_api_key === true;
    const key = await ui.input(
      hasKey ? "ggcode: API key" : `ggcode: API key for ${displayName}`,
      hasKey ? "Leave empty to keep the stored key" : "Paste your API key",
      { password: true, prompt: KEY_PROMPT },
    );
    if (key === undefined) throw cancel("api key");

    const info = await api.getEndpoint(vendor, endpoint);
    const preferred = info.selected_model || info.default_model || "";
    const models = Array.from(new Set([preferred, ...(info.models ?? [])].filter(Boolean)));
    const model = await pickModel(
      ui,
      `ggcode: choose a model (${displayName} / ${endpoints[endpoint].display_name || endpoint})`,
      "Pick a model, or type its id",
      models.map((m) => ({ label: m, value: m })),
      "model",
    );
    plan = { vendor, endpoint, model, displayName, apiKeyToSave: key.trim() || undefined };
  }

  // Every question is answered: commit.
  try {
    if (plan.create) {
      await api.addVendor(plan.vendor, plan.displayName, plan.create.apiKey);
      await api.addEndpoint(plan.vendor, plan.endpoint, plan.create.protocol, plan.create.baseUrl, plan.create.apiKey);
    }
    if (plan.apiKeyToSave) await api.setEndpointAPIKey(plan.vendor, plan.endpoint, plan.apiKeyToSave);
    await api.setActive(plan.vendor, plan.endpoint, plan.model);
  } catch (err) {
    throw new Error(`Saving the provider configuration failed: ${describe(err)}`);
  }
  return {
    vendor: plan.vendor,
    endpoint: plan.endpoint,
    model: plan.model,
    displayName: plan.displayName,
    custom: plan.create !== undefined,
  };
}
