"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { REPO, GUIDE } from "@/lib/site";
import { Icon } from "./Icon";

const links = [
  { href: "/features", label: "Features" },
  { href: "/security", label: "Security" },
  { href: "/download", label: "Download" },
  { href: "/faq", label: "FAQ" }
];

export function Header() {
  const path = usePathname();
  return (
    <header className="header">
      <div className="wrap bar">
        <Link href="/" className="brand" aria-label="NestNAS home">
          <img src="/logo-mark.png" alt="" width={28} height={28} />
          <span>NestNAS</span>
        </Link>
        <nav aria-label="Main">
          {links.map((l) => (
            <Link key={l.href} href={l.href} className={[path === l.href ? "on" : "", l.href === "/download" ? "hide-sm" : ""].join(" ").trim() || undefined}>
              {l.label}
            </Link>
          ))}
          <a href={GUIDE} target="_blank" rel="noopener" className="hide-sm">Guide</a>
        </nav>
        <div className="actions">
          <a href={REPO} target="_blank" rel="noopener" className="icon-link" aria-label="NestNAS on GitHub">
            <Icon name="github" />
          </a>
          <Link href="/download" className="btn primary sm">
            <Icon name="download" size={16} />
            <span>Download</span>
          </Link>
        </div>
      </div>
    </header>
  );
}
