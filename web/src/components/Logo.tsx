export function KitchenSyncLogo({ className = 'h-8 w-8' }: { className?: string }) {
  return (
    <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none" className={className}>
      <rect width="64" height="64" rx="16" fill="#0F172A" stroke="#1E293B" strokeWidth="2" />
      {/* Top-right sync arrow arc */}
      <path d="M14.5 22.5A20 20 0 0 1 48.5 18.5" stroke="#34D399" strokeWidth="3.2" strokeLinecap="round" />
      <path
        d="M43 18.8L49.8 19.6L48.6 12.8"
        stroke="#34D399"
        strokeWidth="3.2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      {/* Bottom-left sync arrow arc */}
      <path d="M49.5 41.5A20 20 0 0 1 15.5 45.5" stroke="#34D399" strokeWidth="3.2" strokeLinecap="round" />
      <path
        d="M21 45.2L14.2 44.4L15.4 51.2"
        stroke="#34D399"
        strokeWidth="3.2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      {/* Kitchen sink gooseneck faucet */}
      <path d="M36 31V23.5A4 4 0 0 0 28 23.5V25" stroke="#F8FAFC" strokeWidth="2.6" strokeLinecap="round" />
      {/* Water droplet */}
      <circle cx="28" cy="28.5" r="1.4" fill="#38BDF8" />
      {/* Sink rim and basin */}
      <path d="M20 32H44" stroke="#F8FAFC" strokeWidth="2.8" strokeLinecap="round" />
      <path
        d="M22.5 32V36.5A5.5 5.5 0 0 0 28 42H36A5.5 5.5 0 0 0 41.5 36.5V32"
        stroke="#F8FAFC"
        strokeWidth="2.6"
        strokeLinejoin="round"
      />
      {/* Drain pipe */}
      <path d="M32 42V45.5" stroke="#94A3B8" strokeWidth="2.4" strokeLinecap="round" />
    </svg>
  )
}
