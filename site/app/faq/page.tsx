import type { Metadata } from "next";
import { REPO } from "@/lib/site";

export const metadata: Metadata = {
  title: "FAQ",
  description: "Frequently asked questions about NestNAS.",
  alternates: { canonical: "/faq" },
};

const faqs = [
  [
    "What do I need?",
    "Any laptop, PC or Raspberry Pi, running Windows, macOS or Linux. NestNAS is a single program that installs with one line. It's tested on Ubuntu Linux and Windows 11. The automated tests also pass on macOS, but everyday use on a Mac hasn't been checked yet, and the Raspberry Pi builds haven't been tried on real hardware.",
  ],
  [
    "Do my photos leave my house?",
    "No. Photo search and face recognition run on your computer. The only download is the optional AI model, once.",
  ],
  [
    "How is it different from Nextcloud or TrueNAS?",
    "It's built for people who just want their own cloud working in minutes. TrueNAS and OpenMediaVault are for disk arrays (RAID, ZFS), and Nextcloud is a collaboration suite. NestNAS is deliberately simpler than both.",
  ],
  [
    "Is it safe to rely on?",
    <>
      It's early software (pre-1.0) and well tested, but it has had no
      independent security audit, and it isn't RAID. Keep a second copy of
      anything irreplaceable. See the{" "}
      <a href={`${REPO}/blob/main/docs/GUIDE.md#known-limitations`}>
        known limitations
      </a>
      .
    </>,
  ],
] as const;

export default function FAQ() {
  return (
    <>
      <section className="page-head wrap">
        <h1>Frequently Asked Questions</h1>
        <p className="lead">Answers to common questions about NestNAS.</p>
      </section>

      <section className="section wrap">
        <dl className="limits">
          {faqs.map(([question, answer]) => (
            <div key={question}>
              <dt>{question}</dt>
              <dd>{answer}</dd>
            </div>
          ))}
        </dl>
      </section>
    </>
  );
}