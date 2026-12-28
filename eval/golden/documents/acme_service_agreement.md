# Acme Cloud Service Agreement

This Acme Cloud Service Agreement (the "Agreement") is entered into between Acme Cloud Inc. and the customer identified in the order form. This document describes the service levels, fees, security commitments, and termination rights that apply to the Acme Cloud platform.

## 1. Definitions

"Service" means the Acme Cloud hosted platform and the application programming interfaces made available by Acme Cloud. "Customer Data" means all electronic data submitted by the customer to the Service. "Downtime" means any period in which the Service is unavailable to the customer, excluding scheduled maintenance announced at least seventy-two hours in advance. "Business Day" means Monday through Friday, excluding public holidays in the customer's billing region.

## 2. Service Levels and Uptime SLA

Acme Cloud commits to a monthly uptime SLA of 99.95 percent for the production Service. The uptime percentage is calculated as the total minutes in the calendar month minus Downtime, divided by the total minutes in the calendar month. If Acme Cloud fails to meet the uptime SLA in a given month, the customer is entitled to a service credit equal to five percent of the monthly fee for each full percentage point below the SLA, capped at thirty percent of the monthly fee. Service credits must be requested within thirty days after the end of the affected month.

Support is available through the Acme Cloud customer portal and by email. Severity 1 incidents, defined as complete loss of access to the production Service for all users, receive a first response within 15 minutes. Severity 2 incidents receive a first response within 1 hour. Severity 3 incidents receive a first response within 8 hours. The support team operates twenty-four hours a day, seven days a week for Severity 1 and Severity 2 incidents.

## 3. Fees and Payment

The customer is billed monthly in advance for the selected plan. The table below lists the monthly prices for each plan. Annual billing receives a 10% discount on the monthly price. Invoices are due within thirty days of the invoice date.

| Plan | Monthly price | Annual discount | Single sign-on | Support |
|---|---|---|---|---|
| Starter | $99 | 10% | No | Email, business hours |
| Professional | $499 | 10% | No | Email and chat, 24/7 |
| Enterprise | $1,999 | 10% | Yes | Dedicated team, 24/7 |

The Enterprise plan includes single sign-on through SAML 2.0 and OpenID Connect, a dedicated support team, and a 99.99 percent uptime SLA for dedicated deployments. Overage fees for additional storage are billed at $0.12 per gigabyte per month. Late payments accrue interest at the rate of 1.0 percent per month.

## 4. Term and Termination

The initial term of this Agreement is twelve months from the effective date and renews automatically for successive twelve-month terms unless either party provides written notice of non-renewal at least thirty days before the end of the current term. Either party may terminate this Agreement for convenience upon thirty days written notice. Either party may terminate this Agreement immediately for a material breach if the breaching party fails to cure the breach within fifteen days after receiving written notice of the breach.

Upon termination, the customer may export Customer Data for thirty days. After that period, Acme Cloud will delete Customer Data from production systems within sixty days and from backup systems within one hundred eighty days.

## 5. Data Protection and Encryption

Acme Cloud encrypts Customer Data at rest using AES-256 encryption and in transit using TLS 1.3. Encryption keys are managed through a dedicated key management service and are rotated at least every ninety days. Customer Data is stored in the region selected by the customer, and Acme Cloud does not transfer Customer Data outside that region except as required by law. Customers may choose data residency in the European Union, the United States, or the Asia Pacific region.

## 6. Security and Certifications

Acme Cloud maintains a security program aligned with ISO 27001 and holds SOC 2 Type II certification. The platform supports multi-factor authentication, role-based access control, and single sign-on through SAML 2.0. Acme Cloud performs independent penetration testing at least annually. Security incidents affecting Customer Data are reported to the affected customers within seventy-two hours of confirmation.

## 7. Liability and Indemnification

Each party's aggregate liability under this Agreement is limited to the total fees paid or payable by the customer in the twelve months preceding the event giving rise to the claim. Neither party is liable for indirect, incidental, special, or consequential damages, including lost profits or lost revenue, even if advised of the possibility of such damages. The limitations in this section do not apply to the customer's payment obligations, breaches of confidentiality, or either party's gross negligence or willful misconduct.

## 8. Incident Response and Escalation

Acme Cloud maintains an incident response team available twenty-four hours a day. Severity 1 incidents receive a first response within 15 minutes and a customer update every thirty minutes until resolution. Severity 2 incidents receive a first response within 1 hour and an update every two hours. Severity 3 incidents receive a first response within 8 hours and an update every business day. A post-incident report is provided within five business days after resolution for Severity 1 incidents.

## 9. Order of Precedence

If there is a conflict between this Agreement and an order form, the order form controls only for the specific terms it addresses. If there is a conflict between this Agreement and the Acme Cloud acceptable use policy, this Agreement controls. Capitalized terms not defined in this Agreement have the meanings given in the order form or the acceptable use policy.
