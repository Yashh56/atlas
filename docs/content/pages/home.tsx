import { useState, type MouseEvent } from "react";
import { Navbar } from "../../components/Navbar";
import { Hero } from "../../components/Hero";
import { PipelineSteps } from "../../components/PipelineSteps";
import { SafetyGuardrails } from "../../components/SafetyGuardrails";
import { SupportedStack } from "../../components/SupportedStack";
import { Quickstart } from "../../components/Quickstart";
import { FAQ } from "../../components/FAQ";
import { WordmarkFooter } from "../../components/WordmarkFooter";

export const frontmatter = {
  title: "Atlas",
  description:
    "Atlas is a self-healing deployment CLI written in Go. It builds locally, diagnoses failures, and ships to your cloud.",
  search: false,
};

export default function Home() {
  const [activeSection, setActiveSection] = useState<string | null>(null);

  const handleNavigateSection = (e: MouseEvent<HTMLAnchorElement>, sectionId: string) => {
    e.preventDefault();
    const target = document.getElementById(sectionId);
    if (!target) return;

    target.scrollIntoView({ behavior: "smooth", block: "start" });

    setActiveSection(null);
    requestAnimationFrame(() => {
      setActiveSection(sectionId);
    });
    setTimeout(() => {
      setActiveSection((prev) => (prev === sectionId ? null : prev));
    }, 520);
  };

  return (
    <div
      data-atlas-landing
      className="bg-[#f9f8f2] dark:bg-[#0c1712] text-[#182720] dark:text-[#f4f8f1] min-h-screen w-full flex flex-col items-start antialiased transition-colors duration-200 selection:bg-[#18382a] selection:text-[#f4f8f1] dark:selection:bg-[#c9f58e] dark:selection:text-[#12251d]"
      style={{ fontFamily: "'Inter', system-ui, -apple-system, sans-serif" }}
    >
      <Navbar onNavigateSection={handleNavigateSection} />
      <Hero onNavigateSection={handleNavigateSection} />
      <PipelineSteps isArriving={activeSection === "how-it-works"} />
      <SafetyGuardrails isArriving={activeSection === "safety"} />
      <SupportedStack isArriving={activeSection === "supported-stack"} />
      <Quickstart isArriving={activeSection === "quickstart"} />
      <FAQ />
      <WordmarkFooter />
    </div>
  );
}
