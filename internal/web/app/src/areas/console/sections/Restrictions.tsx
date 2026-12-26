import { RestrictionsPin, useRestrictionsLead } from "@/components/beamfall/RestrictionsPin";
import { Section } from "../Section";

// Restrictions (CORE-5036): the PIN that unlocks restricted Libraries. The same
// form is on Profile settings for an adult on a manager device; only this page
// links to Library setup, which its reader can open.
export function Restrictions() {
  return (
    <Section heading="navUnlockRestricted" lead={useRestrictionsLead()}>
      <RestrictionsPin setting="console.restrictions.pin" librariesLink />
    </Section>
  );
}
