import { MONO_STYLE } from "./landingData";

export function WordmarkFooter() {
  return (
    <footer className="w-full bg-[#12251d] border-t border-[#223d30] dark:border-[#344b3e] flex flex-col justify-between pt-6 sm:pt-8 overflow-hidden select-none">
      {/* Top Metadata & Attribution Bar */}
      <div
        className="w-full px-4 sm:px-6 md:px-10 flex flex-wrap items-center justify-between gap-2 text-[11px] leading-[16px] text-[#aabeb0]/75 mb-6 sm:mb-10"
        style={MONO_STYLE}
      >
        <span>Autonomous deployments, written in Go.</span>
        <div className="flex items-center gap-4 sm:gap-6">
          <a
            href="https://github.com/Yashh56/atlas"
            target="_blank"
            rel="noreferrer"
            className="hover:text-white transition-colors"
          >
            GitHub
          </a>
          <a href="mailto:opensourceyash@gmail.com" target="_blank" rel="noopener noreferrer" className="hover:text-white transition-colors">Contact</a>
          <span>atlas.yashh56.dev</span>
        </div>
      </div>

      {/* Edge-to-Edge Oversized Wordmark */}
      <div className="w-full px-2 sm:px-4 md:px-6 -mb-[2.5%]">
        <img
          src="/wordmark-dark.svg"
          alt="Atlas"
          className="w-full h-auto block object-contain"
        />
      </div>
    </footer>
  );
}

