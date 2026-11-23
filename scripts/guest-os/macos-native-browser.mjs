// The bound guest user's LaunchAgent owns the browser. SSH callers attach as clients.
import { installMacOSCLIBrowser } from "./macos-cli-browser.mjs";
import { mkdir, writeFile } from "node:fs/promises";
import { homedir } from "node:os";
import path from "node:path";
import { browserSettingsInputs, nativeBrowserDispatch, windowRequest } from "./macos-browser-window.mjs";
import { createTailnetClient } from "./tailnet-client.mjs";
import { relayMacOSBrowser, serveMacOSBrowser } from "./macos-browser-service.mjs";
import { lstat, readFile } from "node:fs/promises";
import { checkedBrowserProfile } from "./browser-protocol.mjs";

const data = path.join(homedir(), "Library", "Application Support", "Cage");
const marker = await lstat("/var/db/cage-guest-os");
if (process.platform !== "darwin" || process.getuid() < 500 || !marker.isFile() || marker.uid !== 0 || (marker.mode & 0o022) ||
    (await readFile("/var/db/cage-guest-os", "utf8")).trim() !== "macos") throw new Error("Cage browser requires its bound guest user");
const directory = path.join(homedir(), "Library", "Caches", "dev.cage.GuestBrowser");
if (process.argv.length > 3 || process.argv[2] && process.argv[2] !== "--service" && process.argv[2] !== "--client")
  throw new Error("Unknown browser service operation");
if (process.argv[2] !== "--service") {
  // Older hosts invoke this file with no arguments. They attach to the same
  // service and receive ownership capability metadata with the first reply.
  await relayMacOSBrowser(directory);
} else {
  const socket = path.join(homedir(), "Library", "Caches", "dev.cage.GuestClaudeWindow", "window.sock");
  const tailnet = createTailnetClient();
  void tailnet.restore().catch(() => {});
  const profile = async input => {
    const value = JSON.stringify(checkedBrowserProfile(input));
    await mkdir(data, { recursive: true, mode: 0o700 });
    const file = path.join(data, "guest-profile.json");
    try { await writeFile(file, value, { flag: "wx", mode: 0o600 }); }
    catch (error) { if (error.code !== "EEXIST" || JSON.stringify(checkedBrowserProfile(JSON.parse(await readFile(file, "utf8")))) !== value) throw error; }
  };
  const dispatch = nativeBrowserDispatch({ settingsInputs: info => browserSettingsInputs(info, path.join(data, "Browser")), window: (action, fields, signal) => windowRequest(socket, action, fields, signal), tailnet, profile });
  const close = async () => {
    tailnet.close();
  };
  const server = await serveMacOSBrowser({ directory, dispatch, close });
  let closeLogin;
  try { closeLogin = await installMacOSCLIBrowser(data, message => server.request(message)); }
  catch (error) { await server.close(); throw error; }
  const shutdown = async () => {
    try { await server.close(); }
    finally { await closeLogin(); }
  };
  process.once("SIGTERM", () => { void shutdown().catch(() => { process.exitCode = 1; }); });
  process.once("SIGINT", () => { void shutdown().catch(() => { process.exitCode = 1; }); });
}
