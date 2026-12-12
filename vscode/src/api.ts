// Client for the ggcode backend's configuration API - the same REST surface
// the WebUI and the daemon expose (`internal/webui/server.go`). Only what
// onboarding and the status bar need; chat runs over the WebSocket inside the
// embedded WebUI, not here.

export interface VendorSummary {
  id: string;
  display_name: string;
  has_api_key: boolean;
  endpoint_ids: string[];
}

export interface EndpointInfo {
  display_name?: string;
  protocol?: string;
  base_url?: string;
  auth_type?: string;
  default_model?: string;
  selected_model?: string;
  models?: string[];
}

export interface ActiveSelection {
  vendor: string;
  endpoint: string;
  model: string;
}

export interface GeneralConfig {
  language?: string;
  default_mode?: string;
}

export interface RuntimeStatus {
  pid?: number;
  workspace?: string;
  agent_busy?: boolean;
  permission_mode?: string;
  vendor?: string;
  endpoint?: string;
  model?: string;
  language?: string;
}

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly path: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

type FetchLike = typeof fetch;

export class ApiClient {
  constructor(
    private readonly baseUrl: string,
    private readonly token: string,
    private readonly fetchImpl: FetchLike = fetch,
  ) {}

  private async request<T>(method: "GET" | "POST" | "PUT" | "DELETE", path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = { Authorization: `Bearer ${this.token}` };
    if (body !== undefined) headers["Content-Type"] = "application/json";
    let res: Response;
    try {
      res = await this.fetchImpl(`${this.baseUrl}${path}`, {
        method,
        headers,
        body: body !== undefined ? JSON.stringify(body) : undefined,
      });
    } catch (err) {
      throw new ApiError(`cannot reach the ggcode backend: ${(err as Error).message}`, 0, path);
    }
    const text = await res.text();
    let data: unknown;
    try {
      data = text ? JSON.parse(text) : undefined;
    } catch {
      data = undefined;
    }
    if (!res.ok) {
      const detail = (data as { error?: unknown } | undefined)?.error;
      throw new ApiError(typeof detail === "string" ? detail : `HTTP ${res.status}`, res.status, path);
    }
    return data as T;
  }

  getVendors(): Promise<VendorSummary[]> {
    return this.request("GET", "/api/vendors");
  }

  getEndpoints(vendor: string): Promise<Record<string, EndpointInfo>> {
    return this.request("GET", `/api/vendors/${encodeURIComponent(vendor)}/endpoints`);
  }

  getEndpoint(vendor: string, endpoint: string): Promise<EndpointInfo> {
    return this.request("GET", `/api/vendors/${encodeURIComponent(vendor)}/endpoints/${encodeURIComponent(endpoint)}`);
  }

  addVendor(name: string, displayName: string, apiKey: string): Promise<{ status: string; vendor: string }> {
    return this.request("POST", "/api/vendors", { name, display_name: displayName, api_key: apiKey });
  }

  addEndpoint(
    vendor: string,
    name: string,
    protocol: string,
    baseUrl: string,
    apiKey: string,
  ): Promise<{ status: string; endpoint: string }> {
    return this.request("POST", `/api/vendors/${encodeURIComponent(vendor)}/endpoints`, {
      name,
      protocol,
      base_url: baseUrl,
      api_key: apiKey,
    });
  }

  /** Stores the key in ggcode's keys.env (never in a YAML file) and references it from the config. */
  setEndpointAPIKey(vendor: string, endpoint: string, apiKey: string): Promise<{ status: string }> {
    return this.request("PUT", `/api/vendors/${encodeURIComponent(vendor)}/endpoints/${encodeURIComponent(endpoint)}/apikey`, {
      api_key: apiKey,
    });
  }

  getActive(): Promise<ActiveSelection> {
    return this.request("GET", "/api/config/active");
  }

  setActive(vendor: string, endpoint: string, model: string): Promise<ActiveSelection> {
    return this.request("PUT", "/api/config/active", { vendor, endpoint, model });
  }

  getGeneral(): Promise<GeneralConfig> {
    return this.request("GET", "/api/config/general");
  }

  setGeneral(patch: GeneralConfig): Promise<{ status: string }> {
    return this.request("PUT", "/api/config/general", patch);
  }

  status(): Promise<RuntimeStatus> {
    return this.request("GET", "/api/status");
  }
}
