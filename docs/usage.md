# Using starling-mcp

Once the server is connected, just talk to your assistant about your money. This page shows what works well and explains how the tools behave, so you know what to expect.

- [Example questions](#example-questions)
- [Example conversations](#example-conversations)
- [Built-in prompts](#built-in-prompts)
- [Money, periods and times](#money-periods-and-times)
- [Spending, income and what's left out](#spending-income-and-whats-left-out)
- [What each insight tool assumes](#what-each-insight-tool-assumes)
- [Owner pay and your own accounts](#owner-pay-and-your-own-accounts)
- [The raw tool](#the-raw-tool)
- [Tips for good results](#tips-for-good-results)

All the names and figures on this page are made up.

## Example questions

**Your accounts**

- *"What's in my accounts, and what's in my Spaces?"* (`starling_get_overview`)
- *"What can my token do? Is it read-only?"* (`starling_get_token_info`)
- *"Which of my cards are switched on for online payments?"* (`starling_list_cards`)

**Spending**

- *"Where did my money go last month?"* (`starling_spending_summary`)
- *"How does this month's eating out compare with last month?"*
- *"What did I spend with Acme Coffee this year?"* (`starling_list_transactions`)
- *"Export my March statement as CSV."* (`starling_export_transactions`)

**Regular payments and income**

- *"What subscriptions am I paying? Has anything gone up in price?"* (`starling_find_recurring`)
- *"When do I get paid, and how much?"* (`starling_income`)
- *"What's coming out before payday? Will I have enough?"* (`starling_upcoming_payments`)
- *"List my direct debits and standing orders."* (`starling_list_direct_debits`, `starling_list_standing_orders`)

**Checks**

- *"Anything odd on my account this month? Have I been charged twice?"* (`starling_find_unusual`)
- *"How low did my balance get over the last three months?"* (`starling_balance_history`)

**Your company**

- *"What salary and dividends have I taken this tax year?"* (`starling_owner_pay`)
- *"Prepare the month-end summary for the business account."* (the `business_month_end` prompt)

## Example conversations

These show the kind of back-and-forth to expect. Your assistant's wording will differ.

### Where did the money go?

> **You:** *Where did my money go last month, and how does it compare with the month before?*
>
> **Assistant:** *In October you spent £2,184.30, up from £1,903.75 in September. The biggest categories were Groceries (£512.40, up 6%), Eating out (£398.20, up 41%) and Bills (£361.00, flat). Eating out is the one that moved: Acme Coffee and Harbour Street Kitchen account for £210 of it. I left out £1,200.00 moved to your Savings Space and £2,500.00 of owner pay from SMITH CONSULTING LTD, so neither is counted as spending or income. Three card payments (£64.10) were still pending and are included, flagged as pending.*

Behind the scenes the assistant used `starling_spending_summary` with `period: "last-month"`, `group_by: "category"` and `compare: "previous"`, then grouped by merchant.

### Subscriptions

> **You:** *What subscriptions am I paying, and has anything gone up?*
>
> **Assistant:** *I found 9 recurring payments costing about £1,046 a year. Two have risen: Example Streaming went from £9.99 to £11.99 in August (from £120 to £144 a year), and Sample Cloud Storage from £2.49 to £2.99 in June. Fictional Gym looks stopped: the last payment was 14 weeks ago. Everything marked high confidence has at least three payments to go on; the annual payment to Demo Insurance is lower confidence because there are only two.*

### Before payday

> **You:** */mcp__starling__payday_check*
>
> **Assistant:** *Payday looks like the 25th (the working day before if it falls on a weekend), 11 days away. You have £1,420.55 now. Before then £868.00 is due: rent £650.00 on the 1st, a direct debit of £124.00 to Sample Energy on the 5th, and estimated subscriptions of £94.00. That leaves about £552.55, with pending card payments already taken off. This covers your main balance only, not bills paid from Spaces.*

## Built-in prompts

The server includes five prompts. Each one is a ready-made, multi-step request that tells the model which tools to use and how to report. Most clients show them as slash commands or in a prompt picker. In Claude Code they're `/mcp__starling__<name>`.

| Prompt | Arguments | What it does |
|---|---|---|
| `monthly_review` | `month` (optional; default last month) | Income, spending by category, the biggest items, what changed since the month before and anything unusual. |
| `subscription_audit` | | Lists recurring payments with price rises, new or stopped ones and their yearly cost, alongside direct debits and standing orders. |
| `payday_check` | | What is due before your next payday and what is left once it is paid. |
| `business_month_end` | `month`, `holder` (optional; default last month, holder `business`) | Month-end summary for a business account: income, spending, owner pay, items that may carry VAT or need a receipt. |
| `find_savings` | `months` (optional; default 3) | Looks back over recent months for categories and subscriptions that are growing, fees and one-off spikes, with ideas and a rough yearly saving. |

Every prompt asks the model to state what each total left out and to repeat any warnings the tools return.

## Money, periods and times

- **Money** is shown with its currency, such as `£1,234.56` or `€12.00`. Amounts in different currencies are **never added together**: totals are per currency.
- **Times** are shown in **UK time** (GMT or BST). Days are whole UK days.
- **Periods** are strings: `last-30-days`, `last-90-days`, `this-month`, `last-month`, `this-year`, `last-year`, `tax-year`, `last-tax-year` (UK tax years run 6 April to 5 April), a month such as `2026-03`, a year `2026`, a tax year `2025-26`, a range `2026-01-01..2026-03-31`, or `accounting-year` and `last-accounting-year` once you set `STARLING_YEAR_END`.
- **Accounts and Spaces.** Insight tools cover every account of one holder, with spending spaces included in their account, grouped by currency. Pass `account` to narrow to one, and `holder` to switch between a personal and a business holder.
- **Identifiers.** Sort codes, account numbers, IBANs and addresses are masked as `••••1234` unless `STARLING_SHOW_IDENTIFIERS=true`.

## Spending, income and what's left out

Every transaction is given a class, which explains what the totals count:

| Class | Meaning | In spending and income totals? |
|---|---|---|
| `spending` | A payment out | Yes |
| `income` | Money in that isn't a refund, a move or owner pay | Yes |
| `refund` | Money back for a purchase | Netted against the spending |
| `internal` | A move between your own accounts and Spaces, a round-up | No, reported separately |
| `owner_pay` | Salary, dividends or drawings between your company and you | No, reported separately |
| `ignored` | Declined, upcoming, reversed and similar entries | No |

Pending card payments are counted and flagged as pending, because they usually settle at close to the same amount. `starling_list_transactions` shows each row's class and the reason for it, so you can see why something was treated as it was. Each insight result has an `excluded` section with what it left out and how much, and `include_internal` on the spending summary counts internal moves if you want them.

## What each insight tool assumes

The insight tools work from the transaction feed, so they are only as good as it is. Their results include the evidence they used (for example "12 payments, every month on the 3rd, give or take 2 days") and a confidence. What each one assumes:

- **`starling_spending_summary`**: spending is net of refunds. Internal moves and owner pay are left out and listed in `excluded`. Categories are Starling's own (personal and business accounts use different ones), shown as readable labels.
- **`starling_find_recurring`**: a stream needs at least **3 payments**, or **2 for quarterly or annual** ones. An annual payment at a merchant you also pay often is only treated as a renewal when the price is identical. Each stream is active, new or stopped, with its class, a confidence, the usual amount, the next expected date, the yearly cost and any price rise. The yearly total counts only real costs: moves to your own accounts (such as an ISA in `STARLING_OWN_ACCOUNTS`) and owner pay are totalled apart. It looks back 18 months by default (up to 6 years).
- **`starling_upcoming_payments`**: forecasts the **main balance only**. Bills paid from spending Spaces are not included. It starts from the **effective balance** (the cleared balance less pending card payments, the figure the Starling app shows), so pending payments are already taken off. It combines standing orders, scheduled payments and direct debits as Starling knows them, plus detected recurring payments as **estimates**. Payments in another currency are listed but not added to the total. "Until payday" uses your detected income.
- **`starling_income`**: regular money in, with the payday rule (such as "the 25th, or the working day before"). Moving paydays around weekends and bank holidays uses England and Wales bank holidays, known for **2020 to 2030**.
- **`starling_balance_history`**: rebuilt backwards from today's balance and settled transactions, so it is only as accurate as the feed. One entry per account.
- **`starling_owner_pay`**: by month and by tax year. A payment with no label from Starling takes the kind (salary, dividend, drawings) of its recurring stream; otherwise it is **unlabelled**, and the result counts how many were inferred and how many are unlabelled. Money moving back to the company is reported as returned.
- **`starling_find_unusual`**: each payment is judged only against earlier ones (the year before the period). Findings are ranked by **severity**, most serious first, capped by `limit` (default 10), with a count of how many more there were. They cover payments much larger than usual, a first sizeable payment to a new merchant, possible duplicate charges, foreign currency fees and recurring price rises. They are prompts to look, not proof of a problem.

The detectors were tuned on synthetic data and Starling's published schemas, not on real accounts. If one misses something or flags the wrong thing, please [report it](https://github.com/mattoddie/starling-mcp/issues/new/choose), with the private details removed.

## Owner pay and your own accounts

If you run a limited company and pay yourself from it, starling-mcp treats that money as **owner pay**, not as ordinary income or spending, on both sides:

- On the **company** account it is salary, dividends or drawings paid out, not a business expense.
- On your **personal** account it is income from your company, kept apart from other income.

Money moving between **your own accounts** is **internal**: your Starling accounts and Spaces, and accounts elsewhere that you have listed in `STARLING_OWN_ACCOUNTS`.

For example, with both tokens configured, `SMITH CONSULTING LTD` paying `J SMITH` £2,500 is owner pay on both sides. If the company is at another bank, list it in `STARLING_COMPANY_ACCOUNTS` to get the same result. If `J SMITH` sends £500 a month to an ISA elsewhere, it is a payment to a person until you list the ISA in `STARLING_OWN_ACCOUNTS`, and internal once you do. Until then, results include a "possible own account" hint. [Configuration](configuration.md#your-own-accounts-and-your-company) has the details.

For reconciling a director's pay, use `starling_owner_pay`. It reports by month and UK tax year, from either side. The `business_month_end` prompt is designed to be used alongside [crunch-mcp](https://github.com/mattoddie/crunch-mcp) for the bookkeeping itself.

## The raw tool

The `raw` toolset has one tool, `starling_rest_get`, which sends a `GET` request to any `/api/v2/...` path, for anything the curated tools don't cover. It is **off by default**: name it in `STARLING_TOOLSETS` (for example `all,raw`) to enable it.

- It can only `GET`. Nothing can make a payment or change anything.
- It returns what Starling sends, so **account numbers, IBANs and addresses are not masked**, unlike every other tool. That is why it is opt-in.
- It is limited by the token's scopes, and its calls go in the [audit log](configuration.md#audit-log) if you set one.
- The response is cut at 1 MiB.

Leave `raw` out if you want the assistant limited to the curated, masked tools.

## Tips for good results

- **Be specific about periods.** *"Last month"*, *"October"* or *"since 1 September"* lead to tighter tool calls than *"recently"*.
- **Ask for evidence.** *"…and show me the payments you based that on"* keeps answers grounded.
- **Ask what was left out.** *"What did you exclude from that total?"* The tools say, and the answer is often the interesting part.
- **Tell it about your other accounts** with `STARLING_OWN_ACCOUNTS` and `STARLING_COMPANY_ACCOUNTS`, so moves and owner pay aren't mistaken for spending.
- **It's not financial or tax advice.** Totals come from the transaction feed and are only as good as the data. Check anything that matters against your statements, and use an accountant for tax.
