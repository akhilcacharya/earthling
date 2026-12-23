import { Component, memo, useEffect, useState, useSyncExternalStore, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { Link, type View } from "./link.ts";

// Apps can use only these. There is no way to send a script or raw HTML.
const tags = new Set(
  "a button code div em footer form h1 h2 h3 header input label li p section small span strong table td textarea th tr ul".split(" "),
);
const inputTypes = new Set(["text", "number", "search", "email", "url", "password"]);

const link = new Link();
link.connect();

function attributes(attrs: Record<string, string>) {
  const out: Record<string, string> = {};
  if (attrs.class) out.className = attrs.class;
  if (attrs.title) out.title = attrs.title;
  if (attrs.placeholder) out.placeholder = attrs.placeholder;
  if (attrs.href && /^(https?:\/\/|\/|#)/i.test(attrs.href)) {
    out.href = attrs.href;
    out.target = "_blank";
    out.rel = "noreferrer";
  }
  return out;
}

// Field keeps what is being typed, and takes the node's value once it is left.
function Field({ tag, attrs, path, listens }: { tag: "input" | "textarea"; attrs: Record<string, string>; path: number[]; listens: boolean }) {
  const [typed, setTyped] = useState<string | null>(null);
  const [focused, setFocused] = useState(false);
  const value = attrs.value ?? "";
  const local = typed !== null && (focused || link.waiting(path));
  const Tag = tag;
  return (
    <Tag
      {...attributes(attrs)}
      {...(tag === "input" ? { type: inputTypes.has(attrs.type ?? "") ? attrs.type : "text" } : {})}
      aria-label={attrs.placeholder ?? attrs.title}
      value={local ? typed : value}
      onFocus={() => {
        setTyped(null);
        setFocused(true);
      }}
      onBlur={() => setFocused(false)}
      onChange={(e) => {
        setTyped(e.target.value);
        if (listens) link.happen(path, "input", e.target.value);
      }}
    />
  );
}

function draw(view: View, path: number[]): ReactNode {
  if (typeof view === "string") return view;
  if (!tags.has(view.tag)) return null;
  const { tag, attrs, on } = view;
  const key = path.join(".");
  if (tag === "input" || tag === "textarea") return <Field key={key} tag={tag} attrs={attrs} path={path} listens={on.includes("input")} />;
  const Tag = tag as "div";
  return (
    <Tag
      key={key}
      {...attributes(attrs)}
      // Or the browser would load the page again.
      onSubmit={tag === "form" ? (e) => e.preventDefault() : undefined}
      onClick={on.includes("click") ? (e) => link.click(path, e.detail > 1) : undefined}
    >
      {view.children.map((c, i) => draw(c, [...path, i]))}
    </Tag>
  );
}

const Screen = memo(({ view }: { view: View }) => <>{draw(view, [])}</>);

// Guard keeps the rest of the page when a screen cannot be drawn, such as one that nests
// thousands deep. It tries again with each new screen.
class Guard extends Component<{ view: View }, { failed: boolean; view: View | null }> {
  state = { failed: false, view: null as View | null };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  static getDerivedStateFromProps(props: { view: View }, state: { view: View | null }) {
    return props.view === state.view ? null : { failed: false, view: props.view };
  }
  render() {
    return this.state.failed ? <p>This screen could not be drawn.</p> : <Screen view={this.props.view} />;
  }
}

function Page() {
  const s = useSyncExternalStore(link.subscribe, link.read);
  useEffect(() => {
    const follow = () => {
      const app = decodeURIComponent(location.hash.slice(1));
      if (app && link.state.apps.includes(app)) link.open(app);
    };
    addEventListener("hashchange", follow);
    return () => removeEventListener("hashchange", follow);
  }, []);
  return (
    <div className="page">
      <nav>
        <div className="brand">
          <span className="globe" aria-hidden="true" />
          Earthling
        </div>
        {s.apps.map((app) => (
          <a key={app} href={"#" + encodeURIComponent(app)} aria-current={app === s.app ? "page" : undefined}>
            {app}
          </a>
        ))}
        <p className="status" data-on={s.connected}>
          {s.connected ? "Connected" : "Reconnecting…"}
        </p>
      </nav>
      <main key={s.app}>
        {s.view !== null ? <Guard view={s.view} /> : s.connected && s.apps.length === 0 ? <p>No apps yet. Add one with earthling install.</p> : null}
      </main>
      <div className="notices" role="status">
        {s.notices.map((n) => (
          <button key={n.id} onClick={() => link.dismiss(n.id)}>
            {n.text}
          </button>
        ))}
      </div>
    </div>
  );
}

createRoot(document.getElementById("root")!).render(<Page />);
