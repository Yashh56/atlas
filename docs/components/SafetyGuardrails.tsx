import { GUARDRAILS, MONO_STYLE } from "./landingData";

interface SafetyGuardrailsProps {
  isArriving: boolean;
}

export function SafetyGuardrails({ isArriving }: SafetyGuardrailsProps) {
  return (
    <section
      id="safety"
      className={`w-full flex flex-col items-center px-6 md:px-[48px] scroll-mt-4 ${
        isArriving ? "atlas-section-arrive" : ""
      }`}
    >
      <div className="w-full max-w-[1200px] bg-[#12251d] dark:border dark:border-[#344b3e] rounded-[12px] px-7 py-10 md:px-[53px] md:py-[55px] flex flex-col lg:flex-row items-start gap-10 lg:gap-[64px]">
        <div className="flex-1 flex flex-col items-start gap-[17px] max-w-[422px]">
          <span className="text-[12px] leading-[18px] tracking-[0.5px] text-[#c9f58e] whitespace-pre" style={MONO_STYLE}>
            {"02  /  SAFETY GUARDRAILS"}
          </span>
          <h2 className="font-semibold text-[34px] md:text-[42px] leading-[1.14] md:leading-[48px] tracking-[-1.6px] text-[#f4f8f1]">
            <span className="block">AI repairs the build.</span>
            <span className="block">Atlas sets the limits.</span>
          </h2>
          <p className="text-[17px] leading-[27px] text-[#aabeb0]">
            The model helps diagnose build errors. Atlas controls what can change, how often it can retry, and when to
            revert.
          </p>
        </div>

        <div className="flex-1 w-full flex flex-col">
          {GUARDRAILS.map((item) => (
            <div key={item.title} className="w-full">
              <div className="h-px w-full bg-[#344b3e]" />
              <div className="py-[15px] flex items-start gap-[14px]">
                <div className="bg-[#213a2c] p-[8px] rounded-[6px] shrink-0">
                  <img src={item.icon} alt="" width={19} height={19} className="block shrink-0" />
                </div>
                <div className="flex flex-col gap-[4px]">
                  <h3 className="font-semibold text-[16px] leading-[22px] text-[#f4f8f1]">{item.title}</h3>
                  <p className="text-[15px] leading-[23px] text-[#aabeb0]">{item.description}</p>
                </div>
              </div>
            </div>
          ))}
          <div className="h-px w-full bg-[#344b3e]" />
        </div>
      </div>
    </section>
  );
}
