Return a JSON object with at most three distinct notes. Use this shape
{"notes":[{"job":"inspected job id","step":1,"title":"specific action","reason":"observed evidence and consequence","check":"one verification and expected outcome"}]}
Use step 0 for a job or a 1-based inspected step. Use short plain text on one line per field. Limit title to 120 bytes, reason to 500 and check to 360. No markdown, links, currency, percent signs, mentions, angle brackets or backticks. Use {"notes":[]} if there is no supported improvement.
