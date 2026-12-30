import Link from "next/link";

export function Brand() {
  return (
    <Link className="wordmark" href="/" aria-label="TrimCI home">
      <svg
        width="34"
        height="32"
        viewBox="0 0 34 32"
        fill="currentColor"
        aria-hidden="true"
        shapeRendering="crispEdges"
      >
        <path d="M18 1h14v4h-4v4h-4v4h8v4h-4v4h-4v4h-4v4h-4v2h-4v-6h3v-6H7v-5h4v-4h4V6h3z" fill="#ff5b25" />
        <path d="M1 6h10v3H1zM0 14h4v4H0zm3 9h8v3H3z" fill="#ff5b25" />
      </svg>
      TrimCI
    </Link>
  );
}

export function GitHubMark({ size = 19 }: { size?: number }) {
  return (
    <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="currentColor">
      <path d="M12 .7a11.6 11.6 0 0 0-3.67 22.6c.58.1.79-.25.79-.56l-.02-2.16c-3.22.7-3.9-1.37-3.9-1.37-.52-1.35-1.29-1.7-1.29-1.7-1.05-.72.08-.7.08-.7 1.17.08 1.78 1.2 1.78 1.2 1.03 1.77 2.71 1.26 3.37.96.1-.75.4-1.26.73-1.55-2.58-.29-5.29-1.29-5.29-5.73 0-1.27.45-2.3 1.2-3.11-.12-.3-.52-1.48.11-3.07 0 0 .98-.31 3.19 1.19a11 11 0 0 1 5.82 0c2.21-1.5 3.18-1.19 3.18-1.19.64 1.59.24 2.77.12 3.07.75.81 1.2 1.84 1.2 3.11 0 4.45-2.72 5.43-5.31 5.72.42.36.79 1.07.79 2.15l-.01 3.18c0 .31.21.67.8.56A11.6 11.6 0 0 0 12 .7Z" />
    </svg>
  );
}
