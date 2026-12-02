import { useEffect, useState, type ComponentType, type ReactNode } from "react";

/**
 * The family shell. Presentational on purpose: it takes `active` and a `linkComponent` instead of
 * importing next/link or usePathname, so the same block works in Next, Vite and Astro.
 *
 * variant="sidebar" — 240px aside on desktop, topbar below md. variant="topbar" — 48px header.
 * variant="none" — children only, for immersive screens (a swipe deck, a player).
 *
 * `container` is the page's container stop (canon §16): the topbar's inner row is constrained to the
 * same width and gutter as the page content, so the wordmark lines up with the column below it. The
 * bar's own border still spans the viewport — full-bleed surface, contained content.
 *
 * The brand is **one icon**, never a logo (§13): pass the project's Phosphor glyph as `mark`
 * (`<FilmSlate weight="fill" />`), not the generated favicon plate. The plate is the favicon and the
 * OG image; in a 48px bar it read as a second, boxed logo beside the wordmark.
 *
 * Below `sm` the bar is identity + actions + a menu button, and the nav lives in a panel under it
 * (§16, "the phone bar"). An inline nav of six roots at 12.5px does not fit 390px: it scrolled, so
 * the last roots were invisible and the one being scrolled past was cut in half.
 */

export type NavItem = {
  href: string;
  label: string;
  icon?: ReactNode;
  badge?: ReactNode;
  external?: boolean;
};

/**
 * A count on a nav item, for work that is **waiting on the person** — a decision to answer, a proposal
 * to apply — never for a total the screen already shows. It renders nothing at zero, so it clears when
 * the work is done, not when the page is visited; and a reader who clicks without acting keeps it.
 *
 * Beside `nav`, not inside it: an app composes `<NavBadge count={n} label="waiting on you" />` into
 * `NavItem.badge`. Give it a `label`: the number alone is not a description.
 */
export type NavBadgeProps = { count: number; label?: string; max?: number };

export function NavBadge({ count, label, max = 99 }: NavBadgeProps) {
  if (!count || count <= 0) return null;
  return (
    <span
      data-state-badge=""
      aria-label={label ? `${count} ${label}` : `${count} waiting`}
      className="ml-auto inline-flex h-4 min-w-4 shrink-0 items-center justify-center border border-primary/30 bg-primary/10 px-1 font-mono text-[10.5px] font-medium leading-none tabular-nums text-[var(--foreground)]"
    >
      {count > max ? `${max}+` : count}
    </span>
  );
}

export type ContainerStop = "default" | "narrow" | "wide" | "none";

type LinkProps = {
  href: string;
  className?: string;
  children: ReactNode;
  target?: string;
  rel?: string;
  "aria-current"?: "page";
};
type LinkLike = ComponentType<LinkProps>;

export type AppShellProps = {
  /** `mark` is the project's Phosphor glyph (§13) — one icon, no plate, no wordmark image. */
  brand: { name: string; mark?: ReactNode; href?: string };
  nav?: NavItem[];
  active?: string;
  variant?: "sidebar" | "topbar" | "none";
  /** Page container stop; must match the page's PageContainer. Canon §16. */
  container?: ContainerStop;
  /**
   * Where the topbar nav sits. `start` (default) keeps the nav beside the wordmark, the
   * shape every app has; `end` right-aligns it against the actions cluster, which is the
   * shape the generated fronts' `.pg-nav` (margin-left:auto) has — the front door uses
   * it so its bar is the same bar as ui.messer.wtf's.
   */
  navAlign?: "start" | "end";
  user?: { name: string; role?: string };
  actions?: ReactNode;
  footer?: ReactNode;
  linkComponent?: LinkLike;
  children: ReactNode;
};

const CONTAINER: Record<ContainerStop, string> = {
  default: "max-w-[var(--shell)]",
  narrow: "max-w-[var(--shell-narrow)]",
  wide: "max-w-[var(--shell-wide)]",
  none: "",
};

const rowBase =
  "relative flex h-8 shrink-0 items-center gap-2 px-3 text-sm no-underline transition-[background-color,color] duration-150";
const rowIdle = "text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--foreground)]";
const rowActive =
  "bg-primary/10 text-[var(--foreground)] after:absolute after:inset-y-0 after:left-0 after:w-0.5 after:bg-primary";

function isActiveHref(href: string, active?: string) {
  if (!active) return false;
  if (href === "/") return active === "/";
  return active === href || active.startsWith(href + "/");
}

function initials(name: string) {
  return name
    .split(/\s+/)
    .map((part) => part[0])
    .join("")
    .slice(0, 2)
    .toUpperCase();
}

/**
 * Phosphor `List` / `X` (regular), inlined: the block imports no icon library, and a 32px menu
 * button with nothing in it is not a control. Rule 9's voice — 16px, `fill`, `currentColor`.
 */
function MenuGlyph({ open }: { open: boolean }) {
  return (
    <svg
      viewBox="0 0 256 256"
      width="16"
      height="16"
      fill="currentColor"
      aria-hidden="true"
      focusable="false"
    >
      {open ? (
        <path d="M205.66,194.34a8,8,0,0,1-11.32,11.32L128,139.31,61.66,205.66a8,8,0,0,1-11.32-11.32L116.69,128,50.34,61.66A8,8,0,0,1,61.66,50.34L128,116.69l66.34-66.35a8,8,0,0,1,11.32,11.32L139.31,128Z" />
      ) : (
        <path d="M224,128a8,8,0,0,1-8,8H40a8,8,0,0,1,0-16H216A8,8,0,0,1,224,128ZM40,72H216a8,8,0,0,0,0-16H40a8,8,0,0,0,0,16ZM216,184H40a8,8,0,0,0,0,16H216a8,8,0,0,0,0-16Z" />
      )}
    </svg>
  );
}

export function AppShell({
  brand,
  nav = [],
  active,
  variant = "sidebar",
  container = "default",
  navAlign = "start",
  user,
  actions,
  footer,
  linkComponent,
  children,
}: AppShellProps) {
  // Hooks run for every variant so the topbar's state cannot desync an immersive screen's render.
  const [menuOpen, setMenuOpen] = useState(false);

  // A route change is a completed navigation: the panel's job is done.
  useEffect(() => {
    setMenuOpen(false);
  }, [active]);

  // Escape closes, and the panel cannot outlive the phone bar it belongs to.
  useEffect(() => {
    if (!menuOpen) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") setMenuOpen(false);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [menuOpen]);

  useEffect(() => {
    const wide = window.matchMedia("(min-width: 640px)");
    const onChange = () => {
      if (wide.matches) setMenuOpen(false);
    };
    wide.addEventListener("change", onChange);
    return () => wide.removeEventListener("change", onChange);
  }, []);

  if (variant === "none") return <>{children}</>;

  const Link = (linkComponent ?? "a") as LinkLike;

  /** The identity slot: one glyph, 20px, ink. The plate is the favicon's job (§13). */
  const brandMark = brand.mark ? (
    <span
      data-brand-mark=""
      aria-hidden="true"
      className="grid size-5 shrink-0 place-items-center [&_img]:size-5 [&_svg]:size-5"
    >
      {brand.mark}
    </span>
  ) : null;

  const brandBlock = (
    <Link href={brand.href ?? "/"} className="flex h-14 shrink-0 items-center gap-2 border-b border-border px-4 text-[var(--foreground)] no-underline">
      {brandMark}
      <span className="truncate font-mono text-sm font-medium uppercase tracking-[0.1em] text-[var(--foreground)]">
        {brand.name}
      </span>
    </Link>
  );

  const navRow = (item: NavItem) => {
    const current = isActiveHref(item.href, active);
    return (
      <Link
        key={item.href}
        href={item.href}
        aria-current={current ? "page" : undefined}
        data-state-selected={current ? "" : undefined}
        target={item.external ? "_blank" : undefined}
        rel={item.external ? "noreferrer" : undefined}
        className={[rowBase, current ? rowActive : rowIdle].join(" ")}
      >
        {item.icon ? (
          <span className="shrink-0 [&_svg]:size-5" aria-hidden="true">
            {item.icon}
          </span>
        ) : null}
        <span className="flex-1 truncate">{item.label}</span>
        {item.badge ? <span className="ml-auto shrink-0">{item.badge}</span> : null}
      </Link>
    );
  };

  const userBlock = user ? (
    <div className="flex items-center gap-2 border-t border-border px-3 py-3">
      <span
        data-avatar=""
        className="grid size-6 shrink-0 place-items-center rounded-full bg-[var(--surface-2)] font-mono text-[10px] text-[var(--foreground)]"
      >
        {initials(user.name)}
      </span>
      <span className="min-w-0">
        <span className="block truncate text-sm">{user.name}</span>
        {user.role ? (
          <span className="block font-mono text-[10.5px] uppercase tracking-[0.1em] text-[var(--text-3)]">
            {user.role}
          </span>
        ) : null}
      </span>
    </div>
  ) : null;

  const sidebar = (
    <aside className="hidden w-60 shrink-0 flex-col border-r border-border bg-[var(--surface)] md:flex">
      {brandBlock}
      <nav aria-label="Main" className="flex-1 overflow-y-auto p-2">
        {nav.map(navRow)}
      </nav>
      {userBlock}
      {actions ? (
        <div className="flex items-center justify-end border-t border-border px-3 py-2">{actions}</div>
      ) : null}
      {footer ? (
        <div className="border-t border-border px-3 py-2 font-mono text-[10.5px] uppercase tracking-[0.1em] text-[var(--text-3)]">
          {footer}
        </div>
      ) : null}
    </aside>
  );

  // The bar's nav is a phone menu; a waiting badge must not disappear behind it (Warden, §18).
  const waiting = nav.some((item) => Boolean(item.badge));

  const topbar = (
    <header
      className={[
        // sticky, like the generated fronts' .pg-bar: the bar stays while the page scrolls under it.
        "sticky top-0 z-30 h-12 shrink-0 border-b border-border bg-[var(--surface)]",
        variant === "sidebar" ? "md:hidden" : "",
      ].join(" ")}
    >
      <div
        data-shell-row=""
        className={[
          "mx-auto flex h-full w-full items-center gap-2 px-4 sm:gap-3 md:px-8",
          // The generated fronts' `.pg-bar__row` is 47px + hairline, 32px padding, 16px gap;
          // an end-aligned bar is that bar, so it takes that gap too.
          navAlign === "end" ? "sm:gap-4" : "sm:gap-6",
          CONTAINER[container],
        ]
          .join(" ")
          .trim()}
      >
        <Link
          href={brand.href ?? "/"}
          className="flex shrink-0 items-center gap-2 text-[var(--foreground)] no-underline"
        >
          {brandMark}
          <span className="hidden font-mono text-sm font-medium uppercase tracking-[0.1em] text-[var(--foreground)] sm:block">
            {brand.name}
          </span>
        </Link>
        <nav
          aria-label="Main"
          className={[
            "hidden min-w-0 flex-1 items-center gap-0 overflow-x-auto sm:flex sm:gap-0.5",
            // `end` right-aligns the LINKS inside the row's free space rather than
            // narrowing the nav: a second `ml-auto` here would split that space with the
            // actions wrapper's own and leave the nav floating mid-bar.
            navAlign === "end" ? "justify-end" : "",
          ]
            .join(" ")
            .trim()}
        >
          {nav.map((item) => {
            const current = isActiveHref(item.href, active);
            return (
              <Link
                key={item.href}
                href={item.href}
                aria-current={current ? "page" : undefined}
                data-state-selected={current ? "" : undefined}
                target={item.external ? "_blank" : undefined}
                rel={item.external ? "noreferrer" : undefined}
                className={[
                  "relative flex h-8 shrink-0 items-center gap-1.5 px-1 text-[12.5px] no-underline transition-[background-color,color] duration-150 sm:px-2 sm:text-sm",
                  current
                    ? "bg-primary/10 text-[var(--foreground)] after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:bg-primary"
                    : rowIdle,
                ].join(" ")}
              >
                {item.icon ? (
                  <span className="shrink-0 [&_svg]:size-4" aria-hidden="true">
                    {item.icon}
                  </span>
                ) : null}
                <span>{item.label}</span>
                {item.badge ? <span className="ml-1 shrink-0">{item.badge}</span> : null}
              </Link>
            );
          })}
        </nav>
        {actions || user ? (
          <div className="ml-auto flex shrink-0 items-center gap-2">
            {actions}
            {user ? (
              <>
                <span
                  data-avatar=""
                  className="grid size-6 place-items-center rounded-full bg-[var(--surface-2)] font-mono text-[10px]"
                >
                  {initials(user.name)}
                </span>
                <span className="hidden text-sm sm:block">{user.name}</span>
              </>
            ) : null}
          </div>
        ) : (
          <span className="ml-auto sm:hidden" aria-hidden="true" />
        )}
        {nav.length ? (
          <button
            type="button"
            data-shell-menu=""
            aria-expanded={menuOpen}
            aria-controls="messer-shell-menu"
            aria-label={waiting ? "Menu — work waiting" : "Menu"}
            onClick={() => setMenuOpen((open) => !open)}
            className="relative grid size-8 shrink-0 place-items-center border border-border bg-[var(--surface)] text-[var(--foreground)] transition-[background-color,border-color] duration-150 hover:bg-[var(--surface-2)] sm:hidden"
          >
            <MenuGlyph open={menuOpen} />
            {waiting && !menuOpen ? (
              <span
                aria-hidden="true"
                className="absolute right-1 top-1 size-1.5 bg-primary"
              />
            ) : null}
          </button>
        ) : null}
      </div>
      {nav.length && menuOpen ? (
        <div
          id="messer-shell-menu"
          // Any tap inside the panel is a decision about a destination, so it closes: the row
          // links keep their own semantics, the panel delegates the dismissal.
          onClick={() => setMenuOpen(false)}
          className="border-t border-border bg-[var(--surface)] sm:hidden"
        >
          <nav aria-label="Main" className="flex flex-col">
            {nav.map((item) => {
              const current = isActiveHref(item.href, active);
              return (
                <Link
                  key={item.href}
                  href={item.href}
                  aria-current={current ? "page" : undefined}
                  data-state-selected={current ? "" : undefined}
                  target={item.external ? "_blank" : undefined}
                  rel={item.external ? "noreferrer" : undefined}
                  className={[
                    "relative flex h-9 shrink-0 items-center gap-2 px-4 text-sm no-underline transition-[background-color,color] duration-150",
                    current
                      ? "bg-primary/10 text-[var(--foreground)] after:absolute after:inset-y-0 after:left-0 after:w-0.5 after:bg-primary"
                      : rowIdle,
                  ].join(" ")}
                >
                  {item.icon ? (
                    <span className="shrink-0 [&_svg]:size-4" aria-hidden="true">
                      {item.icon}
                    </span>
                  ) : null}
                  <span className="flex-1 truncate">{item.label}</span>
                  {item.badge ? <span className="shrink-0">{item.badge}</span> : null}
                </Link>
              );
            })}
          </nav>
        </div>
      ) : null}
    </header>
  );

  return (
    <div className="flex min-h-screen bg-[var(--background)] text-[var(--foreground)]">
      {variant === "sidebar" ? sidebar : null}
      <div className="flex min-w-0 flex-1 flex-col">
        {variant === "topbar" || variant === "sidebar" ? topbar : null}
        <main className="min-w-0 flex-1">{children}</main>
      </div>
    </div>
  );
}
