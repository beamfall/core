import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import "@fontsource-variable/instrument-sans/wght.css";
import "./styles/global.css";
import { AssignInterruptionNotice } from "@/components/assign/AssignInterruptionNotice";
import { ShellErrorBoundary } from "@/components/chrome/ErrorBoundary";
import { TooltipProvider } from "@/components/ui/tooltip";
import { handOffSplash } from "@/lib/brandSplash";
import { I18nProvider } from "@/lib/i18n";
import { LanguagePrefsSync } from "@/lib/LanguagePrefsSync";
import { registerServiceWorker } from "@/lib/pwa";
import { RegisterProvider } from "@/lib/register";
import { preloadSession, SessionProvider } from "@/lib/session";
import { ThemePrefsSync } from "@/lib/theme/ThemePrefsSync";
import { App, GuestApp, isGuestLinkPath, preloadInitialRoute } from "./App";

const container = document.getElementById("root");
if (!container) throw new Error("missing #root");

// BASE_URL is "/web/" (the cutover mount; vite base) — the router basename
// tracks it so client routing works under whichever mount point it is built for.
const basename = import.meta.env.BASE_URL.replace(/\/$/, "");

// Wait briefly for the matched area chunk so a fast load renders it on the
// first pass; on a slow network the route fallback shows after INITIAL_ROUTE_WAIT_MS.
const INITIAL_ROUTE_WAIT_MS = 150;

const pathname = window.location.pathname.slice(basename.length) || "/";
// A guest link (CORE-5112) opens with no session: nothing here may ask for one.
const guestLink = isGuestLinkPath(pathname);

// I18nProvider sits outside the root error boundary so the boundary's own
// panel is localized; the boundary wraps the router and every provider under
// it, so a fault anywhere in the tree leaves a Reload control, never a blank
// root. Per-area boundaries live in App.tsx.
function render() {
  createRoot(container as HTMLElement).render(
    <StrictMode>
      <I18nProvider>
        <TooltipProvider>
          <ShellErrorBoundary>
            <BrowserRouter basename={basename}>
              <RegisterProvider>
                {guestLink ? (
                  <GuestApp />
                ) : (
                  <SessionProvider>
                    <ThemePrefsSync />
                    <LanguagePrefsSync />
                    <AssignInterruptionNotice>
                      <App />
                    </AssignInterruptionNotice>
                  </SessionProvider>
                )}
              </RegisterProvider>
            </BrowserRouter>
          </ShellErrorBoundary>
        </TooltipProvider>
      </I18nProvider>
    </StrictMode>,
  );
}

let rendered = false;
const renderOnce = () => {
  if (rendered) return;
  rendered = true;
  render();
};
const nextFrame = () => new Promise((resolve) => requestAnimationFrame(resolve));
if (!guestLink) void preloadSession();
const firstScreen = Promise.race([
  preloadInitialRoute(pathname),
  new Promise((resolve) => setTimeout(resolve, INITIAL_ROUTE_WAIT_MS)),
])
  .then(renderOnce)
  // Two frames: React commits, then the first screen paints under the splash.
  .then(nextFrame)
  .then(nextFrame);

// The cold-load logo intro (CORE-2556) hands off to the first screen once both are done.
void handOffSplash(firstScreen);

// Install the shell-only service worker (ADR-0007 §1). No-op in dev. A guest
// visits once, so nothing is installed in their browser.
if (!guestLink) registerServiceWorker();
