// The link to the node: one socket, the app being watched, and clicks on their way.

export type View = string | { tag: string; attrs: Record<string, string>; on: Record<string, number>; children: View[] };

export type State = {
  connected: boolean;
  apps: string[];
  app: string | null;
  version: number;
  view: View | null;
  notices: { id: number; text: string }[];
};

// Where in the view something happened, so its handler can be looked up again in a
// newer view.
type Happening = { path: number[]; kind: string; value: string };

export function find(view: View | null, path: number[]): View | undefined {
  let at = view ?? undefined;
  for (const i of path) {
    if (at === undefined || typeof at === "string") return undefined;
    at = at.children[i];
  }
  return at;
}

export const samePath = (a: number[], b: number[]) => a.length === b.length && a.every((n, i) => n === b[i]);

export class Link {
  state: State = { connected: false, apps: [], app: null, version: 0, view: null, notices: [] };
  private socket: WebSocket | null = null;
  private listeners = new Set<() => void>();
  private queue: Happening[] = [];
  // Events sent, by the version of the screen they were for. The node drops one
  // that arrives after the screen has changed, and says so, and we send it again.
  private sent = new Map<number, Happening>();
  private nextNotice = 1;

  subscribe = (f: () => void) => {
    this.listeners.add(f);
    return () => void this.listeners.delete(f);
  };
  read = () => this.state;

  private set(change: Partial<State>) {
    this.state = { ...this.state, ...change };
    for (const f of this.listeners) f();
  }

  connect() {
    const socket = new WebSocket(`${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/socket`);
    this.socket = socket;
    socket.onmessage = (e) => this.receive(JSON.parse(e.data));
    socket.onclose = () => {
      this.sent.clear();
      this.set({ connected: false });
      setTimeout(() => this.connect(), 1000);
    };
  }

  open(app: string) {
    this.queue = [];
    this.sent.clear();
    this.set({ app, view: null, version: 0 });
    this.send({ open: app });
  }

  // happen queues an event. Only the latest of several inputs to one field matters.
  happen(path: number[], kind: string, value: string) {
    const last = this.queue.at(-1);
    if (kind === "input" && last?.kind === "input" && samePath(last.path, path)) last.value = value;
    else this.queue.push({ path, kind, value });
    this.flush();
  }

  // waiting says whether input to a field has yet to reach the node.
  waiting(path: number[]) {
    const current = this.sent.get(this.state.version);
    return [...this.queue, ...(current ? [current] : [])].some((h) => h.kind === "input" && samePath(h.path, path));
  }

  dismiss(id: number) {
    this.set({ notices: this.state.notices.filter((n) => n.id !== id) });
  }

  private send(message: unknown) {
    if (this.socket?.readyState === WebSocket.OPEN) this.socket.send(JSON.stringify(message));
  }

  // One event goes out for each version of the screen.
  private flush() {
    const { app, version, view, connected } = this.state;
    while (connected && app && view !== null && this.queue.length > 0 && !this.sent.has(version)) {
      const next = this.queue.shift()!;
      const at = find(view, next.path);
      const handler = at === undefined || typeof at === "string" ? undefined : at.on[next.kind];
      if (handler === undefined) continue; // it is gone from the screen
      this.sent.set(version, next);
      this.send({ app, version, handler, value: next.value });
    }
  }

  private receive(m: { apps?: string[]; app?: string; version?: number; view?: View; stale?: number; notices?: string[] }) {
    if (m.apps) {
      const wanted = decodeURIComponent(location.hash.slice(1)) || this.state.app;
      const app = m.apps.find((a) => a === wanted) ?? m.apps[0] ?? null;
      const fresh = !this.state.connected;
      this.set({ connected: true, apps: m.apps });
      if (app !== this.state.app || fresh) app ? this.open(app) : this.set({ app: null, view: null });
      return;
    }
    if (m.app !== this.state.app || m.version === undefined) return;
    if (m.stale !== undefined) {
      const again = this.sent.get(m.stale);
      if (again) this.queue.unshift(again);
    }
    for (const version of [...this.sent.keys()]) {
      // Keep the last few, in case the node says they came too late.
      if (version === m.stale || version < m.version - 20) this.sent.delete(version);
    }
    const notices = (m.notices ?? []).map((text) => ({ id: this.nextNotice++, text }));
    for (const n of notices) setTimeout(() => this.dismiss(n.id), 7000);
    this.set({ version: m.version, view: m.view ?? this.state.view, notices: [...this.state.notices, ...notices] });
    this.flush();
  }
}
