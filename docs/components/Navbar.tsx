import { useState, type MouseEvent } from "react";
import { GITHUB_URL } from "./landingData";

interface NavbarProps {
  onNavigateSection: (e: MouseEvent<HTMLAnchorElement>, sectionId: string) => void;
}

export function Navbar({ onNavigateSection }: NavbarProps) {
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);

  const handleToggleTheme = () => {
    const next = document.documentElement.getAttribute("data-theme") === "dark" ? "light" : "dark";
    document.documentElement.setAttribute("data-theme", next);
    try {
      localStorage.setItem("shiso-theme", next);
    } catch {
      // Ignore storage failures
    }
  };

  const handleLinkClick = (e: MouseEvent<HTMLAnchorElement>, sectionId: string) => {
    setMobileMenuOpen(false);
    onNavigateSection(e, sectionId);
  };

  return (
    <header className="w-full flex flex-col items-center px-6 md:px-[48px]">
      <div className="w-full max-w-[1200px] flex items-center justify-between py-[14px]">
        <a href="/" className="flex items-center gap-[9px] shrink-0">
          <span className="flex items-center justify-center p-[6px] rounded-[7px] shrink-0">
            <img src="/logo-dark.svg" alt="" width={28} height={26} className="block shrink-0" />
          </span>
        </a>

        <nav className="hidden md:flex items-center gap-[34px] text-[14px] font-medium leading-[22px] text-[#48594e] dark:text-[#aabeb0]">
          <a
            href="#how-it-works"
            onClick={(e) => handleLinkClick(e, "how-it-works")}
            className="hover:text-[#182720] dark:hover:text-[#f4f8f1] transition-colors"
          >
            How it works
          </a>
          <a
            href="#safety"
            onClick={(e) => handleLinkClick(e, "safety")}
            className="hover:text-[#182720] dark:hover:text-[#f4f8f1] transition-colors"
          >
            Safety
          </a>
          <a
            href="#supported-stack"
            onClick={(e) => handleLinkClick(e, "supported-stack")}
            className="hover:text-[#182720] dark:hover:text-[#f4f8f1] transition-colors"
          >
            Supported stack
          </a>
          <a href="/docs" className="hover:text-[#182720] dark:hover:text-[#f4f8f1] transition-colors">
            Docs
          </a>
        </nav>

        <div className="flex items-center gap-[10px] shrink-0">
          <button
            type="button"
            onClick={handleToggleTheme}
            aria-label="Toggle color theme"
            title="Toggle light/dark mode"
            className="border border-[#cdd5c8] dark:border-[#344b3e] rounded-[7px] p-[11px] flex items-center justify-center hover:bg-[#f3f4ec] dark:hover:bg-[#1a3026] transition-colors cursor-pointer text-[#182720] dark:text-[#f4f8f1]"
          >
            <svg
              className="atlas-icon-sun w-[18px] h-[18px]"
              fill="none"
              viewBox="0 0 24 24"
              stroke="currentColor"
              strokeWidth={2}
            >
              <circle cx="12" cy="12" r="4" />
              <path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" />
            </svg>
            <svg
              className="atlas-icon-moon w-[18px] h-[18px]"
              fill="none"
              viewBox="0 0 24 24"
              stroke="currentColor"
              strokeWidth={2}
            >
              <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
            </svg>
          </button>

          <a
            href={GITHUB_URL}
            target="_blank"
            rel="noreferrer"
            className="border border-[#cdd5c8] dark:border-[#344b3e] rounded-[7px] px-[14px] py-[11px] flex items-center gap-[8px] hover:bg-[#f3f4ec] dark:hover:bg-[#1a3026] transition-colors shrink-0"
          >
            <i className="devicon-github-original text-[18px] leading-none" />

          </a>

          <button
            type="button"
            onClick={() => setMobileMenuOpen((prev) => !prev)}
            aria-label="Toggle navigation menu"
            aria-expanded={mobileMenuOpen}
            className="md:hidden border border-[#cdd5c8] dark:border-[#344b3e] rounded-[7px] p-[11px] flex items-center justify-center hover:bg-[#f3f4ec] dark:hover:bg-[#1a3026] transition-colors cursor-pointer text-[#182720] dark:text-[#f4f8f1]"
          >
            <svg className="w-[18px] h-[18px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" strokeWidth={2}>
              {mobileMenuOpen ? (
                <path strokeLinecap="round" strokeLinejoin="round" d="M6 18L18 6M6 6l12 12" />
              ) : (
                <path strokeLinecap="round" strokeLinejoin="round" d="M4 6h16M4 12h16M4 18h16" />
              )}
            </svg>
          </button>
        </div>
      </div>

      {mobileMenuOpen && (
        <nav className="md:hidden w-full max-w-[1200px] pb-[14px] flex flex-col gap-[8px] text-[14px] font-medium text-[#48594e] dark:text-[#aabeb0]">
          <a
            href="#how-it-works"
            onClick={(e) => handleLinkClick(e, "how-it-works")}
            className="py-2 px-3 rounded-[6px] hover:bg-[#f3f4ec] dark:hover:bg-[#1a3026] hover:text-[#182720] dark:hover:text-[#f4f8f1] transition-colors"
          >
            How it works
          </a>
          <a
            href="#safety"
            onClick={(e) => handleLinkClick(e, "safety")}
            className="py-2 px-3 rounded-[6px] hover:bg-[#f3f4ec] dark:hover:bg-[#1a3026] hover:text-[#182720] dark:hover:text-[#f4f8f1] transition-colors"
          >
            Safety
          </a>
          <a
            href="#supported-stack"
            onClick={(e) => handleLinkClick(e, "supported-stack")}
            className="py-2 px-3 rounded-[6px] hover:bg-[#f3f4ec] dark:hover:bg-[#1a3026] hover:text-[#182720] dark:hover:text-[#f4f8f1] transition-colors"
          >
            Supported stack
          </a>
          <a
            href="/docs"
            className="py-2 px-3 rounded-[6px] hover:bg-[#f3f4ec] dark:hover:bg-[#1a3026] hover:text-[#182720] dark:hover:text-[#f4f8f1] transition-colors"
          >
            Docs
          </a>
        </nav>
      )}

      <div className="w-full max-w-[1200px] h-px bg-[#cdd5c8] dark:bg-[#344b3e]" />
    </header>
  );
}
