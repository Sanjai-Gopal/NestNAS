import Link from "next/link";
import { REPO, GUIDE, SECURITY_MD, RELEASE } from "@/lib/site";

export function Footer() {
  return (
    <footer className="footer">
      <div className="wrap cols">
        <div>
          <Link href="/" className="brand">
            <img src="/logo-mark.png" alt="" width={24} height={24} />
            <span>NestNAS</span>
          </Link>
          <p>Private cloud storage on your own computer. Free and open source under the MIT licence.</p>
        </div>
        <div>
          <h4>Product</h4>
          <Link href="/features">Features</Link>
          <Link href="/security">Security</Link>
          <Link href="/download">Download</Link>
          <Link href="/faq">FAQ</Link>
        </div>
        <div>
          <h4>Resources</h4>
          <a href={GUIDE}>User guide</a>
          <a href={`${RELEASE}`}>Release notes</a>
          <a href={SECURITY_MD}>Threat model</a>
        </div>
        <div>
          <h4>Project</h4>
          <a href={REPO}>Source code</a>
          <a href={`${REPO}/blob/main/.github/CONTRIBUTING.md`}>Contribute</a>
          <a href={`${REPO}/issues`}>Report an issue</a>
          <a href={`${REPO}/blob/main/LICENSE`}>Licence</a>
        </div>
      </div>
      <div className="wrap legal">
        <span>© {new Date().getFullYear()} NestNAS contributors</span>
        <span>
          Made by <a href="https://www.saranshjain.dev/">Saransh Jain</a>
        </span>
      </div>
    </footer>
  );
}
