import { expect, test } from "bun:test";
import { Link, type View } from "./link";

// A socket that keeps what was sent, for a node played by the test.
class FakeSocket {
  static OPEN = 1;
  static last: FakeSocket;
  readyState = 1;
  sent: any[] = [];
  onmessage: (e: { data: string }) => void = () => {};
  onclose = () => {};
  constructor() {
    FakeSocket.last = this;
  }
  send(text: string) {
    this.sent.push(JSON.parse(text));
  }
  tell(m: unknown) {
    this.onmessage({ data: JSON.stringify(m) });
  }
}
Object.assign(globalThis, { WebSocket: FakeSocket, location: { protocol: "http:", host: "x", hash: "" } });

const node = (tag: string, on: Record<string, number>, ...children: View[]): View => ({ tag, attrs: {}, on, children });
const rows = (...names: string[]) => node("ul", {}, ...names.map((name, i) => node("li", {}, name, node("button", { click: i }, "Agree"))));

function start(view: View) {
  const link = new Link();
  link.connect();
  const socket = FakeSocket.last;
  socket.tell({ apps: ["tab"] });
  socket.tell({ app: "tab", version: 1, view });
  socket.sent = [];
  return { link, socket };
}

test("a click that comes too late is sent again if its row is still there", () => {
  const { link, socket } = start(rows("Bread", "Milk"));
  link.click([1, 1]);
  expect(socket.sent).toEqual([{ app: "tab", version: 1, handler: 1, value: "" }]);
  socket.tell({ app: "tab", version: 2, stale: 1, view: rows("Bread", "Milk", "Tea") });
  expect(socket.sent.at(-1)).toEqual({ app: "tab", version: 2, handler: 1, value: "" });
});

test("it never lands on another row", () => {
  const { link, socket } = start(rows("Bread", "Milk"));
  link.click([1, 1]);
  socket.tell({ app: "tab", version: 2, stale: 1, view: rows("Tea", "Bread", "Milk") });
  expect(socket.sent.length).toBe(1);
  expect(link.state.notices.length).toBe(1);
});

test("the second click of two does not agree to the next row", () => {
  const { link, socket } = start(rows("Bread", "Milk"));
  link.click([0, 1]);
  link.click([0, 1]);
  socket.tell({ app: "tab", version: 2, view: rows("Milk") });
  expect(socket.sent.length).toBe(1);
});

test("typing in a row does not stop its button", () => {
  const field = (value: string): View => ({ tag: "input", attrs: { value }, on: { input: 0 }, children: [] });
  const view = (value: string) => node("ul", {}, node("li", {}, field(value), node("button", { click: 1 }, "Save")));
  const { link, socket } = start(view(""));
  link.happen([0, 0], "input", "x");
  link.click([0, 1]);
  socket.tell({ app: "tab", version: 2, view: view("x") });
  expect(socket.sent.map((m) => m.handler)).toEqual([0, 1]);
});

test("a click outside a list is sent again as before", () => {
  const { link, socket } = start(node("div", {}, "0", node("button", { click: 0 }, "Add")));
  link.click([1]);
  socket.tell({ app: "tab", version: 2, stale: 1, view: node("div", {}, "1", node("button", { click: 5 }, "Add")) });
  expect(socket.sent.at(-1).handler).toBe(5);
});

test("a waiting click does not land on another button in the same place", () => {
  const { link, socket } = start(node("div", {}, node("button", { click: 0 }, "Back")));
  link.click([0]);
  socket.tell({ app: "tab", version: 2, stale: 1, view: node("div", {}, node("button", { click: 0 }, "Yes, delete it")) });
  expect(socket.sent.length).toBe(1);
  expect(link.state.notices.length).toBe(1);
});

test("the second half of a double click counts only for the same thing", () => {
  const { link, socket } = start(rows("Bread", "Milk"));
  link.click([0, 1]);
  socket.tell({ app: "tab", version: 2, view: rows("Milk") });
  link.click([0, 1], true);
  expect(socket.sent.length).toBe(1);
  expect(link.state.notices.length).toBe(0);
  link.click([0, 1]); // a new click, not part of the double one
  expect(socket.sent.length).toBe(2);
});

test("quick clicks on one button all count", () => {
  const { link, socket } = start(node("div", {}, "0", node("button", { click: 0 }, "Add one")));
  link.click([1]);
  link.click([1], true);
  socket.tell({ app: "tab", version: 2, view: node("div", {}, "1", node("button", { click: 0 }, "Add one")) });
  expect(socket.sent.length).toBe(2);
});

test("the address does not keep the name of a screen that is gone", () => {
  const { link, socket } = start("");
  socket.tell({ apps: ["give", "new app"] });
  location.hash = "#new%20app";
  link.open("new app");
  socket.tell({ apps: ["give"] });
  expect([location.hash, link.state.app]).toEqual(["give", "give"]);
  socket.tell({ apps: ["give", "new app"] });
  expect(link.state.app).toBe("give");
  location.hash = "";
});
