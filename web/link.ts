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
// newer view. A click also remembers what its button said, and its row if it was in a
// list, as buttons change and rows move.
type Happening = { path: number[]; kind: string; value: string; target?: string; repeat?: boolean };
type Row = { path: number[]; said: string };

export function find(view: View | null, path: number[]): View | undefined {
  let at = view ?? undefined;
  for (const i of path) {
    if (at === undefined || typeof at === "string") return undefined;
    at = at.children[i];
  }
  return at;
}

export const samePath = (a: number[], b: number[]) => a.length === b.length && a.every((n, i) => n === b[i]);

// What a row of a list says, without what changes by itself: the numbers of its
// handlers and what is typed in it.
const said = (view: View): string =>
  typeof view === "string"
    ? JSON.stringify(view)
    : JSON.stringify([view.tag, Object.entries(view.attrs).filter(([name]) => name !== "value")]) + view.children.map(said).join();

// The innermost row of a list that a place is in.
export function rowOf(view: View | null, path: number[]): Row | undefined {
  for (let n = path.length; n >= 0; n--) {
    const at = find(view, path.slice(0, n));
    if (at !== undefined && typeof at !== "string" && at.tag === "li") return { path: path.slice(0, n), said: said(at) };
  }
  return undefined;
}

// What a click on a place is for, as far as a person can see.
function targetOf(view: View | null, path: number[]): string {
  const at = find(view, path);
  return JSON.stringify([at === undefined ? null : said(at), rowOf(view, path)?.said]);
}

export class Link {
  state: State = { connected: false, apps: [], app: null, version: 0, view: null, notices: [] };
  private socket: WebSocket | null = null;
  private listeners = new Set<() => void>();
  private queue: Happening[] = [];
  // Events sent, by the version of the screen they were for. The node drops one
  // that arrives after the screen has changed, and says so, and we send it again.
  private sent = new Map<number, Happening>();
  private nextNotice = 1;
  private clicked = ""; // the target of the last click
  private next: string | null = null; // the app to go to once this one has had everything
  private hurry: ReturnType<typeof setTimeout> | undefined;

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
      // Only the event for the present screen had no answer yet. It may have arrived, so
      // typing is sent again, which does no harm twice, and a click is not.
      const lost = this.sent.get(this.state.version);
      this.sent.clear();
      if (lost?.kind === "input") this.queue.unshift(lost);
      else if (lost) this.notice("The connection broke during your click. Look whether it was done.");
      this.set({ connected: false });
      setTimeout(() => this.connect(), 1000);
    };
  }

  // open goes to an app. What was typed and clicked in the one before still goes out
  // first, unless that takes too long.
  open(app: string) {
    clearTimeout(this.hurry);
    this.next = null;
    if (app === this.state.app) return;
    if (this.state.connected && this.unfinished()) {
      this.next = app;
      this.hurry = setTimeout(() => {
        this.notice("Your last change may not have been saved.");
        this.go(app);
      }, 2000);
    } else this.go(app);
  }

  private unfinished() {
    return this.state.view !== null && (this.queue.length > 0 || this.sent.has(this.state.version));
  }

  private go(app: string) {
    clearTimeout(this.hurry);
    this.next = null;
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

  // click is told when it is not the first of a quick run of clicks, such as the second
  // half of a double click. That one is for the same thing as the first. If the first
  // has put something else under the pointer, it must not count for that.
  click(path: number[], repeat = false) {
    const target = targetOf(this.state.view, path);
    if (repeat && target !== this.clicked) return;
    this.clicked = target;
    this.queue.push({ path, kind: "click", value: "", target, repeat });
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

  private notice(text: string) {
    const id = this.nextNotice++;
    setTimeout(() => this.dismiss(id), 7000);
    this.set({ notices: [...this.state.notices, { id, text }] });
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
      if (next.target !== undefined && targetOf(view, next.path) !== next.target) {
        // The click was meant for what was there before.
        if (!next.repeat) this.notice("That changed just before your click, so nothing was done. Look again.");
        continue;
      }
      this.sent.set(version, next);
      this.send({ app, version, handler, value: next.value });
    }
    if (this.next !== null && !this.unfinished()) this.go(this.next);
  }

  private receive(m: { failed?: boolean; apps?: string[]; app?: string; version?: number; view?: View; stale?: number; notices?: string[] }) {
    if (m.failed) {
      this.sent.delete(this.state.version);
      this.notice("The node could not do that. Nothing was changed.");
      this.flush();
      return;
    }
    if (m.apps) {
      const wanted = decodeURIComponent(location.hash.slice(1)) || this.state.app;
      const app = m.apps.find((a) => a === wanted) ?? m.apps[0] ?? null;
      const fresh = !this.state.connected;
      // Do not go on naming one that is gone, or its link would do nothing once it is back.
      if (location.hash && app !== null && app !== wanted) location.hash = encodeURIComponent(app);
      this.set({ connected: true, apps: m.apps });
      if (app === null) this.set({ app, view: null });
      else if (app !== this.state.app) this.go(app);
      else if (fresh) this.send({ open: app }); // what is on the screen and on its way stays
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
    this.set({ version: m.version, view: m.view ?? this.state.view });
    for (const text of m.notices ?? []) this.notice(text);
    this.flush();
  }
}
