# Platform 2.0 push

Select the sending site in GVA and copy its webhook URL and alert token. Paste only the token, omitting the `Bearer ` prefix.

- For VPN delivery, use the HTTP address of the tunnel gateway, such as `http://10.10.12.1:9444/api/site-control/alerts/ingest`. Delivery stops when the VPN disconnects. Existing HTTPS URLs for the same VPN gateway on port 9444 also use HTTP inside the tunnel.
- For public delivery, use HTTPS, such as `https://gva.example.com/api/site-control/alerts/ingest`.

Save and enable the channel, then select it in a notification rule. The channel sends severity 1 and 2 firing and recovery events. Enable recovery notifications on the alert rule so GVA can merge recoveries with their original incidents. GVA identifies the customer from the site token.
