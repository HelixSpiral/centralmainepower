Central Maine Power - wrapper
---

This is a simple package used to query the Central Maine Power website for information.

### Outage reports

`Latest()` requests just the statewide report. To see towns, pass a county
name as listed in that report. The names below are fictional.

```go
client := centralmainepower.New(&centralmainepower.Config{})
report, err := client.Outage.Latest()
if err != nil {
    return err
}
if _, listed := report.Counties["Fable"]; !listed {
    return nil
}

towns, err := client.Outage.Towns("Fable")
if err != nil {
    return err
}
for _, town := range towns {
    fmt.Println(town.Name, town.Total, town.WithoutPower)
    if town.Name == "Fox & Owl" {
        streets, err := town.Streets()
        if err != nil {
            return err
        }
        for _, street := range streets {
            fmt.Println(street.Name, street.WithoutPower, street.EstimatedRestoration)
        }
    }
}
```

`Towns` reads a fresh statewide page and follows only the selected county
link. An unlisted county returns an error. Call `Streets` on a returned town
to read its linked page. A report with no outages returns an empty result.
Counts and restoration estimates are strings. An estimate can be blank.

`Towns` and `Streets` reject redirects and follow only HTML links in the
same directory and origin as the parent report. `Latest` retains the
redirect policy of the supplied HTTP client.
