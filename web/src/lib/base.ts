// How this page is served, read once. EasyManager shows the app inside its own console through a reverse proxy; the
// server injects window.__EASY__ into index.html from the proxy's X-Easy-Embed header. Standalone it is false.
// The one definition: AppShell, the embed bridge and the section navbar (SectionLayout) all read EMBED.

/** EMBED: served inside EasyManager's console (no sidebar, no top bar, no section navbar: the console has them). */
export const EMBED: boolean = typeof window !== 'undefined' && (window as { __EASY__?: { embed?: boolean } }).__EASY__?.embed === true
