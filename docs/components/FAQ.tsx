import { useState } from "react";
import { FAQ_ITEMS, MONO_STYLE } from "./landingData";

export function FAQ() {
  const [openIndex, setOpenIndex] = useState<number | null>(0);

  return (
    <section className="w-full flex flex-col items-center px-6 md:px-[48px] py-[88px]">
      <div className="w-full max-w-[1200px] flex flex-col lg:flex-row items-start gap-10 lg:gap-[74px]">
        <div className="flex-1 flex flex-col items-start gap-[12px] max-w-[392px]">
          <span
            className="text-[12px] leading-[18px] tracking-[0.5px] text-[#18382a] dark:text-[#c9f58e] whitespace-pre"
            style={MONO_STYLE}
          >
            {"05  /  FAQ"}
          </span>
          <h2 className="font-semibold text-[34px] md:text-[44px] leading-[1.18] md:leading-[52px] tracking-[-1.5px] md:tracking-[-1.9px] text-[#182720] dark:text-[#f4f8f1]">
            Common questions
          </h2>
        </div>

        <div className="flex-1 w-full flex flex-col">
          {FAQ_ITEMS.map((item, idx) => {
            const isOpen = openIndex === idx;
            return (
              <div key={item.question} className="w-full">
                <div className="h-px w-full bg-[#cdd5c8] dark:bg-[#344b3e]" />
                <div className="py-[15px] flex flex-col gap-[9px]">
                  <button
                    type="button"
                    onClick={() => setOpenIndex(isOpen ? null : idx)}
                    aria-expanded={isOpen}
                    className="w-full flex items-center justify-between gap-[14px] text-left cursor-pointer"
                  >
                    <span className="font-semibold text-[16px] leading-[23px] text-[#182720] dark:text-[#f4f8f1]">
                      {item.question}
                    </span>
                    <img
                      src={isOpen ? "/landing/collapse.svg" : "/landing/expand.svg"}
                      alt=""
                      width={17}
                      height={17}
                      className="block shrink-0 dark:brightness-0 dark:invert"
                    />
                  </button>
                  {isOpen && (
                    <p className="text-[16px] leading-[25px] text-[#48594e] dark:text-[#aabeb0] max-w-[660px]">
                      {item.answer}
                    </p>
                  )}
                </div>
              </div>
            );
          })}
          <div className="h-px w-full bg-[#cdd5c8] dark:bg-[#344b3e]" />
        </div>
      </div>
    </section>
  );
}
