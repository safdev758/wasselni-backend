# RideFlow Driver Verification Policy (Algeria)

## Purpose
Admins must verify drivers before they receive ride requests. Automated OCR may pre-approve documents; human review resolves edge cases.

## Required documents
A driver should have these distinct document types uploaded and approved:
1. drivers_license_front — Algerian Permis de Conduire (front)
2. drivers_license_back — license back / MRZ
3. vehicle_registration — Carte Grise
4. insurance — valid automobile insurance (Assurance)

Optional but recommended: selfie (liveness).

## OCR confidence rules
- confidence >= 90%: document may be auto-approved
- confidence 70–89%: status needs_review — admin must decide
- confidence < 70%: reject — ask driver to re-upload with better lighting

## Driver account states
- pending_verification: onboarding complete, awaiting verification
- approved + is_verified=true: may go online and receive rides
- rejected: cannot operate; documents or identity failed
- flagged: suspicious; hold until senior review

## Gender and women-only rides
- gender on profile should match license OCR when available
- gender_verified=true required for female drivers on women-only rides
- admin may set gender_verified with source=admin after manual check

## Vehicle consistency checks
- Plate on Carte Grise should match vehicle plate in driver profile
- Make/model/year on registration should be plausible vs declared vehicle
- Insurance expiry_date must be in the future

## License validity
- expiry_date on license must be in the future
- license_number and name should be present on OCR extraction
- Categories on license should include at least B for passenger cars

## Fraud and rejection signals
Reject or flag if:
- Multiple documents rejected or stuck in needs_review without resolution
- Name on license clearly mismatches profile name (allow minor spelling)
- Expired insurance or license
- Missing vehicle registration or insurance entirely
- Selfie liveness_score below 0.7 when selfie provided

## Approve when
- All four core document types approved OR admin overrides with documented reason
- No critical expiry or identity mismatch
- Vehicle data internally consistent

## Flag when
- Uncertain identity match but not clearly fraudulent
- OCR needs_review on more than one critical document
- Unusual cancellation rate or incomplete onboarding data
