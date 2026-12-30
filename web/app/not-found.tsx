import Link from "next/link";

export default function NotFound() {
  return (
    <main className="site-missing">
      <p className="hero-kicker">TrimCI</p>
      <h1>Page not found</h1>
      <p>That page is not on this site.</p>
      <div className="site-missing-actions">
        <Link className="btn btn-primary" href="/">Back to home</Link>
        <Link className="btn" href="/app">Open workspace</Link>
      </div>
    </main>
  );
}
